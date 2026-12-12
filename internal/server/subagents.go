package server

// Subagents on any agent (docs/design/SUBAGENTS.md): the agent of a chat
// starts a fresh agent for one job, on any harness and model Socrates has -
// Claude Code may start Codex on gpt-6.2-sol, and the other way round. A
// subagent is a document in the store (store.Subagent) and an ordinary chat
// of its own (its options' "subagent"): the same host, accounts, automatic
// retry and switch at a limit as any other, filed in the background so that
// it interrupts nobody, in the folder of the chat that started it. The final
// answer of its turn is its report, which reaches the agent that started it
// exactly once: as the answer of wait_for_subagents when that waits for it,
// else as a message into its chat (which wakes its agent).
//
// The subagent clock is a loop like the task clock (tasks.go): every pass
// reads the subagents again, ends the jobs whose turn ended and delivers the
// reports nobody has, so everything survives a restart - the document says
// what is running and what was delivered, the chat's journal how it stands.
//
//	POST /api/subagents/{id}/stop   → {"subagent": subagentView}   the person stops one

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/saschazesiger/SocratesAgent/internal/accounts"
	"github.com/saschazesiger/SocratesAgent/internal/agent"
	"github.com/saschazesiger/SocratesAgent/internal/agent/chattools"
	"github.com/saschazesiger/SocratesAgent/internal/agenthost"
	"github.com/saschazesiger/SocratesAgent/internal/catalog"
	"github.com/saschazesiger/SocratesAgent/internal/harnesses"
	"github.com/saschazesiger/SocratesAgent/internal/store"
	"github.com/saschazesiger/SocratesAgent/internal/termux"
)

// The subagent clock's rules.
const (
	// subTick is the longest the clock sleeps between two passes.
	subTick = 5 * time.Second
	// subJobLimit is how long one job of a subagent may take, retries and
	// a switch at a limit included, before it is stopped.
	subJobLimit = 3 * time.Hour
	// subStartLimit is how long a job may wait to reach the subagent's
	// agent, and subHostFailLimit how long a host that failed to come up
	// is given before the job counts as not started.
	subStartLimit    = 10 * time.Minute
	subHostFailLimit = 2 * time.Minute
	// subLimitGrace is how long a job a usage limit stopped is given to go
	// on on another account.
	subLimitGrace = 2 * time.Minute
	// subsPerChat and subsInAll bound the subagents that run at once.
	subsPerChat = 8
	subsInAll   = 30
	// subsKept is how many subagents a chat keeps listed; older ones that
	// ended go, with their chats.
	subsKept = 30
	// subTitleRunes bounds a subagent's title.
	subTitleRunes = 80
	// subWaitPoll is how often a waiting call looks at its subagents.
	subWaitPoll = time.Second
)

// subClock runs the subagents.
type subClock struct {
	srv  *Server
	wake chan struct{}
	// clock is a test's time (setNow); time.Now without one.
	clock atomic.Value
	// jobLimit, startLimit, hostFailLimit, limitGrace and waitMax are the
	// rules above, fields so that a test can run them fast.
	jobLimit, startLimit, hostFailLimit, limitGrace, waitMax time.Duration
	// mu keeps two looks (a pass, a waiting call) from acting on the same
	// subagent at once.
	mu sync.Mutex
	// waiting counts, per subagent, the calls waiting for its report: the
	// clock delivers none of theirs as a message meanwhile.
	wmu     sync.Mutex
	waiting map[string]int
}

func newSubClock(s *Server) *subClock {
	return &subClock{srv: s, wake: make(chan struct{}, 1), jobLimit: subJobLimit, startLimit: subStartLimit,
		hostFailLimit: subHostFailLimit, limitGrace: subLimitGrace, waitMax: chattools.WaitMax, waiting: map[string]int{}}
}

func (sc *subClock) now() time.Time {
	if f, ok := sc.clock.Load().(func() time.Time); ok {
		return f()
	}
	return time.Now()
}

// setNow sets the clock a test runs the subagents on.
func (sc *subClock) setNow(f func() time.Time) { sc.clock.Store(f) }

// poke makes the clock look again now.
func (sc *subClock) poke() {
	if sc == nil {
		return
	}
	select {
	case sc.wake <- struct{}{}:
	default:
	}
}

// start runs the clock until ctx ends. The first pass runs at once.
func (sc *subClock) start(ctx context.Context) {
	go func() {
		for {
			sc.pass(ctx)
			timer := time.NewTimer(subTick)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			case <-sc.wake:
				timer.Stop()
			}
		}
	}()
}

// pass looks at every subagent: a running one whose job ended is put down,
// and a report nobody has is delivered.
func (sc *subClock) pass(ctx context.Context) {
	subs, err := sc.srv.store.ListSubagents()
	if err != nil {
		log.Printf("subagents: could not read them: %v", err)
		return
	}
	for i := range subs {
		if ctx.Err() != nil {
			return
		}
		a := subs[i]
		if a.Running() {
			sc.look(ctx, a.ID)
			if now, err := sc.srv.store.GetSubagent(a.ID); err == nil {
				a = now
			}
		}
		if (a.Undelivered() || sending(&a)) && !sc.waitedFor(a.ID) {
			sc.deliver(ctx, a.ID)
		}
	}
}

// waitedFor is whether a call waits for the subagent's report now.
func (sc *subClock) waitedFor(id string) bool {
	sc.wmu.Lock()
	defer sc.wmu.Unlock()
	return sc.waiting[id] > 0
}

// hold marks the subagents as waited for until the returned func is called.
func (sc *subClock) hold(ids []string) func() {
	sc.wmu.Lock()
	for _, id := range ids {
		sc.waiting[id]++
	}
	sc.wmu.Unlock()
	return func() {
		sc.wmu.Lock()
		for _, id := range ids {
			if sc.waiting[id]--; sc.waiting[id] <= 0 {
				delete(sc.waiting, id)
			}
		}
		sc.wmu.Unlock()
		// What the call did not take goes as a message.
		sc.poke()
	}
}

/* --------------------------------------------------- a subagent's chat */

// subOptions is what a subagent's chat says about the subagent it is.
type subOptions struct {
	ID     string `json:"id"`
	Parent string `json:"parent"`
}

// subOfRow is the subagent a chat is, nil for a chat that is none.
func subOfRow(row *store.Session) *subOptions {
	if row == nil || len(row.Options) == 0 {
		return nil
	}
	var o struct {
		Sub *subOptions `json:"subagent"`
	}
	if json.Unmarshal(row.Options, &o) != nil || o.Sub == nil || o.Sub.ID == "" {
		return nil
	}
	return o.Sub
}

// subRepo is the GitHub repository a subagent works in: the worktree of the
// chat that started it, whose git asks for that chat's credentials (repos.go
// credential); nil for a parent in a folder.
func (s *Server) subRepo(o *subOptions) *chattools.Repo {
	parent, err := s.store.GetSession(o.Parent)
	if err != nil || parent.Repo == "" {
		return nil
	}
	return &chattools.Repo{FullName: parent.Repo, Branch: parent.Branch, Base: parent.Base,
		Worktree: parent.Workdir, URL: s.repoURL(parent.Repo)}
}

// unattended is whether nobody reads the chat: a run of a recurring task or
// a subagent. It gets no verdict, pushes nothing and stays in the background.
func unattended(row *store.Session) bool { return taskOfRow(row) != nil || subOfRow(row) != nil }

// subTools is the subagent a chat is, as its tools carry it.
func (s *Server) subTools(o *subOptions) *chattools.Sub {
	out := &chattools.Sub{ID: o.ID, Parent: "a chat that is gone"}
	if a, err := s.store.GetSubagent(o.ID); err == nil {
		out.Title = a.Title
	}
	if row, err := s.store.GetSession(o.Parent); err == nil {
		out.Parent = row.Title
	}
	return out
}

/* ------------------------------------------------------- the agents */

// subHarnesses is the agents a subagent may run on, from the catalogue:
// those with a chat, switched on, installed and with an account signed in
// that may be used automatically, the chat's own first.
func (s *Server) subHarnesses(own string, wait bool) []catalog.Agent {
	ready, _ := s.subHarnessesAll(own, wait)
	return ready
}

// subHarnessesAll is subHarnesses, and the agents left out only because no
// account of theirs that may be used automatically is signed in.
func (s *Server) subHarnessesAll(own string, wait bool) (ready, signedOut []catalog.Agent) {
	if s.catalog == nil {
		return nil, nil
	}
	snap, ok := s.catalog.Current()
	if !ok && wait {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		snap = s.catalog.Get(ctx)
		cancel()
	}
	settings := s.Settings()
	accts, _ := s.store.ListAccounts()
	for _, a := range withFakeAgent(snap.Agents) {
		if checkChatHarness(a.ID, settings) != nil || !a.Installed {
			continue
		}
		if a.ID != own && !s.hasSignedInAccount(accts, a.ID) {
			signedOut = append(signedOut, a)
			continue
		}
		ready = append(ready, a)
	}
	sort.SliceStable(ready, func(i, j int) bool { return ready[i].ID == own && ready[j].ID != own })
	return ready, signedOut
}

// hasSignedInAccount is whether an account of the agent that may be used
// automatically is signed in: a subagent names no account, and on an agent
// without one it fails at its first turn. The chat's own agent is taken as
// it is: the chat runs on it.
func (s *Server) hasSignedInAccount(list []store.Account, agentName string) bool {
	for i := range list {
		if list[i].Agent != agentName || !list[i].Enabled || !list[i].Automatic {
			continue
		}
		if list[i].State == accounts.SignedIn || s.accounts.refreshed(list[i]).State == accounts.SignedIn {
			return true
		}
	}
	return false
}

// subagentHarnesses is subHarnesses as a launch carries them to the tools.
// A launch does not wait for a discovery: without one, the chat's own agent.
func (s *Server) subagentHarnesses(own string) []chattools.SubagentHarness {
	var out []chattools.SubagentHarness
	for _, a := range s.subHarnesses(own, false) {
		out = append(out, chattools.SubagentHarness{ID: a.ID, Label: a.Label, DefaultModel: a.DefaultModel, Own: a.ID == own})
	}
	if len(out) == 0 && own != "" {
		out = append(out, chattools.SubagentHarness{ID: own, Own: true})
	}
	return out
}

// withFakeAgent is the catalogue's agents with the scripted agent of the
// tests when it is switched on and not among them, as the page offers it
// (answerCatalog): it has no CLI to probe.
func withFakeAgent(list []catalog.Agent) []catalog.Agent {
	if _, ok := agent.Lookup(agent.FakeHarness); !ok {
		return list
	}
	for _, a := range list {
		if a.ID == agent.FakeHarness {
			return list
		}
	}
	return append(append([]catalog.Agent(nil), list...), fakeCatalogEntry())
}

// harnessLabel is an agent's name ("Codex"), its id when the catalogue does
// not know it.
func (s *Server) harnessLabel(id string) string {
	if s.catalog != nil {
		if snap, ok := s.catalog.Cached(); ok {
			snap.Agents = withFakeAgent(snap.Agents)
			if a, found := snap.Agent(id); found && a.Label != "" {
				return a.Label
			}
		}
	}
	return id
}

// pickHarness is the agent want names, of those a subagent may run on: by
// its id or its name, in any case and spacing ("Claude Code", "claude-code"),
// or by the start of either ("claude").
func pickHarness(list []catalog.Agent, want string) (catalog.Agent, bool) {
	norm := func(v string) string {
		return strings.Map(func(r rune) rune {
			if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
				return r
			}
			return -1
		}, strings.ToLower(v))
	}
	w := norm(want)
	if w == "" {
		return catalog.Agent{}, false
	}
	for _, a := range list {
		if norm(a.ID) == w || norm(a.Label) == w {
			return a, true
		}
	}
	var hits []catalog.Agent
	for _, a := range list {
		if strings.HasPrefix(norm(a.ID), w) || strings.HasPrefix(norm(a.Label), w) || strings.HasPrefix(w, norm(a.ID)) {
			hits = append(hits, a)
		}
	}
	if len(hits) == 1 {
		return hits[0], true
	}
	return catalog.Agent{}, false
}

// harnessIDs is the agents' ids for a refusal.
func harnessIDs(list []catalog.Agent) string {
	var ids []string
	for _, a := range list {
		ids = append(ids, a.ID)
	}
	if len(ids) == 0 {
		return "none"
	}
	return strings.Join(ids, ", ")
}

// subModel decides the agent, model and effort of a new subagent from what
// the call asked: the agent it names (the chat's own when it names none),
// and the model it names on it. A model named without an agent is looked for
// in the chat's own agent first, then in the others: one other agent that
// knows it by its id or name, or as the only one that knows it at all, is
// taken. No model is the agent's default.
func (s *Server) subModel(own, wantAgent, wantModel, effort string) (harness, model, eff string, err error) {
	list, signedOut := s.subHarnessesAll(own, true)
	if len(list) == 0 {
		return "", "", "", errors.New("Socrates has no agent switched on and installed to run a subagent on. Tell the person.")
	}
	wantAgent, wantModel = strings.TrimSpace(wantAgent), strings.TrimSpace(wantModel)
	var pick catalog.Agent
	switch {
	case wantAgent != "":
		a, ok := pickHarness(list, wantAgent)
		if out, signedOff := pickHarness(signedOut, wantAgent); !ok && signedOff {
			return "", "", "", fmt.Errorf("agent: %s has no account signed in that may be used automatically, so a subagent cannot run on it now. Tell the person "+
				"(they sign in, or allow an account, under Admin → Accounts), or take another agent: %s.", out.ID, harnessIDs(list))
		}
		if !ok {
			return "", "", "", fmt.Errorf("agent: %q is none of the agents a subagent may run on: %s.", wantAgent, harnessIDs(list))
		}
		pick = a
	case wantModel == "":
		pick = list[0]
		if pick.ID != own {
			if a, ok := pickHarness(list, own); ok {
				pick = a
			}
		}
	default:
		// The model names its agent.
		type hit struct {
			agent catalog.Agent
			exact bool
		}
		var hits []hit
		for _, a := range list {
			models := s.taskModels(a.ID, true)
			if found, exact := findModel(models, wantModel); found != nil {
				if a.ID == own {
					hits = []hit{{a, exact}}
					break
				}
				hits = append(hits, hit{a, exact})
			}
		}
		var exact []hit
		for _, h := range hits {
			if h.exact {
				exact = append(exact, h)
			}
		}
		switch {
		case len(hits) == 1:
			pick = hits[0].agent
		case len(exact) == 1:
			pick = exact[0].agent
		case len(hits) == 0:
			return "", "", "", fmt.Errorf("model: no agent knows a model %q. Look the models up with %s and pass one of their ids, with its agent.",
				wantModel, chattools.ListModels)
		default:
			var ids []string
			for _, h := range hits {
				ids = append(ids, h.agent.ID)
			}
			return "", "", "", fmt.Errorf("model: %q is a model of more than one agent (%s): say which with agent.", wantModel, strings.Join(ids, ", "))
		}
	}
	if wantModel == "" {
		wantModel = pick.DefaultModel
		if wantModel == "" {
			for _, m := range pick.Models {
				if m.Default {
					wantModel = m.ID
					break
				}
			}
		}
		if wantModel == "" {
			// The CLI's own default: nothing to check.
			return pick.ID, "", strings.ToLower(strings.TrimSpace(effort)), nil
		}
	}
	model, eff, err = s.taskModel(pick.ID, wantModel, effort)
	if err != nil {
		return "", "", "", fmt.Errorf("%w (agent %s). %s lists them with what each is for.", err, pick.ID, chattools.ListModels)
	}
	return pick.ID, model, eff, nil
}

/* ------------------------------------------------------- the tools */

// subArgs is the arguments of the subagent tools.
type subArgs struct {
	Agent     string   `json:"agent"`
	Query     string   `json:"query"`
	Prompt    string   `json:"prompt"`
	Model     string   `json:"model"`
	Effort    string   `json:"effort"`
	Title     string   `json:"title"`
	Subagent  string   `json:"subagent"`
	Subagents []string `json:"subagents"`
	Text      string   `json:"text"`
	Reason    string   `json:"reason"`
}

// subagentTool answers a call of one of the subagent tools; ok is false for
// a tool that is not one of them.
func (t *chatToolServer) subagentTool(ctx context.Context, row *store.Session, tool string, raw json.RawMessage) (chattools.Response, bool) {
	switch tool {
	case chattools.ListModels, chattools.StartSubagent, chattools.WaitSubagents, chattools.MessageSub,
		chattools.StopSubagent, chattools.ListSubagents:
	default:
		return chattools.Response{}, false
	}
	var a subArgs
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &a); err != nil {
			// One id where a list is asked for is that list.
			var loose map[string]any
			if json.Unmarshal(raw, &loose) == nil {
				if one, ok := loose["subagents"].(string); ok {
					loose["subagents"] = []string{one}
				}
				fixed, _ := json.Marshal(loose)
				err = json.Unmarshal(fixed, &a)
			}
			if err != nil {
				return chattools.Response{Text: "The arguments could not be read: " + err.Error(), Error: true}, true
			}
		}
	}
	s := t.srv
	if unattended(row) {
		return chattools.Response{Text: "A subagent or a run of a recurring task starts no subagents.", Error: true}, true
	}
	switch tool {
	case chattools.ListModels:
		return s.listAgentModels(row, a), true
	case chattools.StartSubagent:
		return s.startSubagent(ctx, row, a), true
	case chattools.WaitSubagents:
		return s.waitSubagents(ctx, row, a), true
	case chattools.MessageSub:
		return s.messageSubagent(ctx, row, a), true
	case chattools.StopSubagent:
		return s.stopSubagentTool(ctx, row, a), true
	}
	return s.listSubagents(row), true
}

// subModelsShown is how many models list_agent_models shows of one agent
// when it lists every agent, and subModelsMax of one agent asked for.
const (
	subModelsShown = 25
	subModelsMax   = 120
)

// listAgentModels is list_agent_models.
func (s *Server) listAgentModels(row *store.Session, a subArgs) chattools.Response {
	list, signedOut := s.subHarnessesAll(row.Harness, true)
	if len(list) == 0 {
		return chattools.Response{Text: "Socrates has no agent switched on and installed to run a subagent on.", Error: true}
	}
	if strings.TrimSpace(a.Agent) != "" {
		one, ok := pickHarness(list, a.Agent)
		if !ok {
			return chattools.Response{Text: fmt.Sprintf("agent: %q is none of the agents a subagent may run on: %s.", a.Agent, harnessIDs(list)), Error: true}
		}
		list = []catalog.Agent{one}
	}
	words := strings.Fields(strings.ToLower(a.Query))
	var b strings.Builder
	b.WriteString("The agents a subagent may run on, and their models (id, name: what it is for; efforts; ★ the person's " +
		"favourite). Pass the agent's id as agent and a model's id as model to " + chattools.StartSubagent + ".\n")
	shown := 0
	for _, h := range list {
		models := s.taskModels(h.ID, true)
		fav := map[string]bool{}
		for _, m := range h.Picks {
			fav[m.ID] = true
		}
		var match []harnesses.Model
		for _, m := range models {
			if modelMatches(m, words) {
				match = append(match, m)
			}
		}
		head := "\n## `" + h.ID + "`"
		if h.Label != "" {
			head += " - " + h.Label
		}
		if h.ID == row.Harness {
			head += " (your own agent)"
		}
		b.WriteString(head + "\n")
		if h.DefaultModel != "" {
			b.WriteString("Default model: `" + h.DefaultModel + "`.\n")
		}
		if len(models) == 0 {
			b.WriteString("It lists no models: any id its CLI takes may be passed.\n")
			continue
		}
		if len(match) == 0 {
			b.WriteString("No model matches the query.\n")
			continue
		}
		max := subModelsShown
		if len(list) == 1 {
			max = subModelsMax
		}
		for i, m := range match {
			if i == max {
				fmt.Fprintf(&b, "… and %d more: narrow them down with query (and agent %q).\n", len(match)-i, h.ID)
				break
			}
			shown++
			b.WriteString(modelLine(m, fav[m.ID]) + "\n")
		}
	}
	if len(signedOut) > 0 && strings.TrimSpace(a.Agent) == "" {
		b.WriteString("\nNot available: " + harnessIDs(signedOut) + " (no account signed in that may be used automatically; the person signs in, or allows one, under Admin → Accounts).\n")
	}
	if shown == 0 && len(words) > 0 {
		b.WriteString("\nNo model matches " + fmt.Sprintf("%q", a.Query) + ": call it without query to see them all.\n")
	}
	return chattools.Response{Text: b.String()}
}

// modelMatches is whether every word is in the model's id, name, hint or
// provider.
func modelMatches(m harnesses.Model, words []string) bool {
	hay := strings.ToLower(m.ID + " " + m.Label + " " + m.Hint + " " + m.Group)
	for _, w := range words {
		if !strings.Contains(hay, w) {
			return false
		}
	}
	return true
}

// modelLine is one model as list_agent_models shows it.
func modelLine(m harnesses.Model, favourite bool) string {
	line := "- `" + m.ID + "`"
	if m.Label != "" && !strings.EqualFold(m.Label, m.ID) {
		line += " " + m.Label
	}
	if m.Hint != "" {
		line += ": " + flat(m.Hint)
	}
	if len(m.Efforts) > 0 {
		line += "; efforts " + strings.Join(m.Efforts, ", ")
		if m.DefaultEffort != "" {
			line += " (default " + m.DefaultEffort + ")"
		}
	}
	if m.Default {
		line += "; the agent's default"
	}
	if favourite {
		line += " ★"
	}
	return line
}

// newSubagentID is a new subagent's id.
func newSubagentID() string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return "sub_" + hex.EncodeToString(b[:])
}

// startSubagent is start_subagent.
func (s *Server) startSubagent(ctx context.Context, row *store.Session, a subArgs) chattools.Response {
	fail := func(text string) chattools.Response { return chattools.Response{Text: text, Error: true} }
	prompt := strings.TrimSpace(a.Prompt)
	switch {
	case prompt == "":
		return fail(`Give the subagent its job: start_subagent takes {"prompt": "the job, complete", "agent": "...", "model": "..."}.`)
	case len([]rune(prompt)) > chattools.MaxPrompt:
		return fail(fmt.Sprintf("The prompt is longer than %d characters: say it shorter, or write the details into a file and name it.", chattools.MaxPrompt))
	}
	subs, err := s.store.ListSubagents()
	if err != nil {
		return fail(err.Error())
	}
	mine, all := 0, 0
	for _, sub := range subs {
		if sub.Running() {
			all++
			if sub.Chat == row.ID {
				mine++
			}
		}
	}
	if mine >= subsPerChat {
		return fail(fmt.Sprintf("This chat has %d subagents running, the most it may at once: wait for them (%s) or stop one (%s).",
			mine, chattools.WaitSubagents, chattools.StopSubagent))
	}
	if all >= subsInAll {
		return fail(fmt.Sprintf("Socrates runs %d subagents already, the most it may at once. Wait for yours, or do the job yourself.", all))
	}
	harness, model, effort, err := s.subModel(row.Harness, a.Agent, a.Model, a.Effort)
	if err != nil {
		return fail(err.Error())
	}
	workdir := row.Workdir
	if info, err := os.Stat(workdir); workdir == "" || err != nil || !info.IsDir() {
		return fail("This chat's folder is not there, so a subagent could not work in it.")
	}
	title := cutRunes(flat(a.Title), subTitleRunes)
	if title == "" {
		title = cutRunes(strings.Join(strings.Fields(prompt)[:min(8, len(strings.Fields(prompt)))], " "), subTitleRunes)
	}
	now := s.subs.now().UnixMilli()
	sub := &store.Subagent{
		ID: newSubagentID(), Chat: row.ID, Child: termux.NewID(), Title: title, Prompt: prompt,
		Harness: harness, Model: model, Effort: effort, Workdir: workdir,
		State: store.SubagentRunning, Jobs: 1, TurnAt: now,
	}
	if err := s.store.CreateSubagent(sub); err != nil {
		return fail(err.Error())
	}
	if err := s.makeSubChat(ctx, row, sub); err != nil {
		log.Printf("subagents: %s did not start: %v", sub.ID, err)
		if child, gerr := s.store.GetSession(sub.Child); gerr == nil {
			_ = s.deleteSession(ctx, child.ID)
		}
		_ = s.store.DeleteSubagent(sub.ID)
		s.events.poke()
		return fail("The subagent could not be started: " + err.Error())
	}
	s.pruneSubagents(ctx, row.ID)
	s.subs.poke()
	s.events.poke()
	log.Printf("subagents: %s started by chat %s on %s %s in chat %s", sub.ID, row.ID, harness, model, sub.Child)
	return chattools.Response{Text: fmt.Sprintf("Started the subagent %s “%s” on %s, in %s. Its report reaches you once: "+
		"call %s when you need it before you can go on; otherwise go on with other work or end your turn, and it "+
		"arrives as a message when the subagent is done.", sub.ID, title, s.agentWords(harness, model, effort), workdir,
		chattools.WaitSubagents)}
}

// agentWords is an agent and its model in words: "Codex, gpt-6.2-sol (effort
// high)".
func (s *Server) agentWords(harness, model, effort string) string {
	out := s.harnessLabel(harness) + ", " + modelOr(model)
	if effort != "" {
		out += " (effort " + effort + ")"
	}
	return out
}

// makeSubChat makes a subagent's chat and sends it its job.
func (s *Server) makeSubChat(ctx context.Context, parent *store.Session, sub *store.Subagent) error {
	// It names no account, so it needs one Socrates may use by itself
	// (accountHub.pick); it switches at a limit to another such, and always
	// goes on by itself when the limit renews: its parent waits on it.
	if err := s.accounts.automaticRefusal(sub.Harness); err != nil {
		return err
	}
	opts := withChatAccount(nil, "", true)
	opts = withAutoContinue(opts, true)
	if mcp := chatOption(parent.Options, "mcp"); len(mcp) > 0 && string(mcp) != "null" {
		opts = withOption(opts, "mcp", mcp)
	}
	if chosen := chatOption(parent.Options, "skills"); len(chosen) > 0 && string(chosen) != "null" {
		opts = withOption(opts, "skills", chosen)
	}
	opts = withOption(opts, "subagent", subOptions{ID: sub.ID, Parent: parent.ID})
	row := &store.Session{
		ID: sub.Child, ClientID: "subagent-" + sub.ID,
		Title: sub.Title, TitleSource: store.TitleUser, Harness: sub.Harness, Model: sub.Model, Effort: sub.Effort,
		Workdir: sub.Workdir, WorkdirMode: store.WorkdirCustom,
		Kind: store.KindChat, State: store.StateRunning, Options: opts,
	}
	if err := s.store.CreateSession(row); err != nil {
		return err
	}
	if row.ID != sub.Child {
		return errors.New("its chat was made twice")
	}
	// A subagent interrupts nobody: no push, no question in the person's
	// way, and the other chats do not see it.
	if err := s.store.SetSessionStatus(row.ID, store.StatusBackground); err != nil {
		return err
	}
	if _, err := agenthost.MakePages(s.dataDir, row.ID); err != nil {
		log.Printf("subagents: chat %s: could not make its pages folder: %v", row.ID, err)
	}
	p, err := s.chats.peer(row.ID)
	if err != nil {
		return err
	}
	p.report()
	parentAgent := s.harnessLabel(parent.Harness)
	if pp, err := s.chats.peer(parent.ID); err == nil {
		if sum := pp.summary(); sum.Model != "" {
			parentAgent += ", " + sum.Model
		} else if parent.Model != "" {
			parentAgent += ", " + parent.Model
		}
	}
	note := chattools.SubNote(chattools.SubBrief{ID: sub.ID, Title: sub.Title, Parent: parent.Title, Agent: parentAgent,
		Self: s.agentWords(sub.Harness, sub.Model, sub.Effort), Workdir: sub.Workdir})
	one, cancel := context.WithTimeout(ctx, createTimeout)
	defer cancel()
	code, answer := p.command(one, agenthost.Command{Op: agenthost.OpSend, ClientID: fmt.Sprintf("subagent-%s-job-1", sub.ID),
		Text: sub.Prompt, Note: note, Notice: agent.NoticeSubagentJob,
		Reason: fmt.Sprintf("The subagent “%s”, started by the agent of “%s”.", sub.Title, parent.Title),
		Sender: &agent.Sender{Chat: parent.ID, Title: parent.Title, Harness: parent.Harness, Subagent: sub.ID, Job: 1}})
	if code >= 300 && code != http.StatusAccepted {
		return fmt.Errorf("its job could not be sent: %v", answer["error"])
	}
	s.events.poke()
	return nil
}

// ownSubagent is a subagent of the chat's, or the words of the refusal.
func (s *Server) ownSubagent(row *store.Session, id string) (store.Subagent, string) {
	id = strings.TrimSpace(id)
	if id == "" {
		return store.Subagent{}, "Name the subagent by its id (sub_…), as start_subagent or " + chattools.ListSubagents + " gives it."
	}
	a, err := s.store.GetSubagent(id)
	if err != nil || a.Chat != row.ID {
		return a, fmt.Sprintf("This chat has no subagent %q: %s lists yours.", id, chattools.ListSubagents)
	}
	return a, ""
}

// waitSubagents is wait_for_subagents: it waits until every subagent it
// waits for is done, or waitMax passed, and returns the reports of those
// done, which no message then brings again.
func (s *Server) waitSubagents(ctx context.Context, row *store.Session, a subArgs) chattools.Response {
	var ids []string
	if len(a.Subagents) > 0 {
		for _, id := range a.Subagents {
			sub, refused := s.ownSubagent(row, id)
			if refused != "" {
				return chattools.Response{Text: refused, Error: true}
			}
			ids = append(ids, sub.ID)
		}
	} else {
		subs, err := s.store.ListSubagents()
		if err != nil {
			return chattools.Response{Text: err.Error(), Error: true}
		}
		for _, sub := range subs {
			if sub.Chat == row.ID && (sub.Running() || sub.Undelivered() || sending(&sub)) {
				ids = append(ids, sub.ID)
			}
		}
		if len(ids) == 0 {
			return chattools.Response{Text: "None of your subagents is running, and no report is waiting for you: " +
				"every report has reached you already. " + chattools.ListSubagents + " lists them."}
		}
	}
	began := s.subs.now().UnixMilli()
	release := s.subs.hold(ids)
	defer release()
	deadline := time.NewTimer(s.subs.waitMax)
	defer deadline.Stop()
	tick := time.NewTicker(subWaitPoll)
	defer tick.Stop()
	for {
		running := 0
		for _, id := range ids {
			if sub, err := s.store.GetSubagent(id); err == nil && sub.Running() {
				s.subs.look(ctx, id)
				if sub, err = s.store.GetSubagent(id); err == nil && sub.Running() {
					running++
				}
			}
		}
		if running == 0 {
			break
		}
		select {
		case <-ctx.Done():
			// The call was withdrawn: what it did not take goes as a
			// message.
			return chattools.Response{Text: "The wait was cancelled.", Error: true}
		case <-deadline.C:
		case <-tick.C:
			continue
		}
		break
	}
	var b strings.Builder
	var still []string
	for _, id := range ids {
		sub, err := s.store.GetSubagent(id)
		if err != nil {
			fmt.Fprintf(&b, "## %s\n\nIt is gone (its chat was deleted).\n\n", id)
			continue
		}
		if sub.Running() {
			still = append(still, fmt.Sprintf("%s “%s” (running for %s)", sub.ID, sub.Title,
				spanWords(int64(s.subs.now().Sub(time.UnixMilli(sub.TurnAt))/time.Second), false)))
			continue
		}
		if sub.Delivered == store.DeliveredMessage && (sub.DeliveredAt == 0 || sub.DeliveredAt >= began) {
			// Taken for a message just before this call held it.
			fmt.Fprintf(&b, "## %s “%s”: %s\n\nIts report is on its way to you as a message.\n\n", sub.ID, sub.Title, sub.State)
			continue
		}
		again := sub.Delivered != ""
		if !again {
			if _, err := s.store.UpdateSubagent(id, func(x *store.Subagent) error {
				if !x.Undelivered() {
					again = true
					return nil
				}
				x.Delivered, x.DeliveredAt = store.DeliveredTool, s.subs.now().UnixMilli()
				return nil
			}); err != nil {
				continue
			}
		}
		b.WriteString(s.reportText(&sub, again) + "\n\n")
	}
	if len(still) > 0 {
		fmt.Fprintf(&b, "Still running after this wait: %s. Call %s again if you need them before you can go on; "+
			"otherwise go on or end your turn, and each report arrives as a message when it is done.",
			strings.Join(still, ", "), chattools.WaitSubagents)
	}
	s.events.poke()
	return chattools.Response{Text: strings.TrimSpace(b.String())}
}

// reportText is a subagent's report as a call returns it: a heading with how
// it ended, and its report or why it failed. again marks one that reached
// the agent before.
func (s *Server) reportText(sub *store.Subagent, again bool) string {
	head := fmt.Sprintf("## %s “%s” (%s): %s", sub.ID, sub.Title, s.agentWords(sub.Harness, sub.Model, sub.Effort), sub.State)
	if again {
		head += " - you had this report before"
	}
	var body string
	switch {
	case sub.State == store.SubagentDone && strings.TrimSpace(sub.Report) != "":
		body = sub.Report
	case sub.State == store.SubagentDone:
		body = "It ended its turn without a report."
	default:
		body = strings.TrimSpace(sub.Error)
		if sub.Report != "" {
			body += "\n\nWhat it said last:\n\n" + sub.Report
		}
	}
	return head + "\n\n" + body
}

// messageSubagent is message_subagent: a follow-up into the subagent's
// conversation, whose report reaches the agent as the first one did.
func (s *Server) messageSubagent(ctx context.Context, row *store.Session, a subArgs) chattools.Response {
	fail := func(text string) chattools.Response { return chattools.Response{Text: text, Error: true} }
	sub, refused := s.ownSubagent(row, a.Subagent)
	if refused != "" {
		return fail(refused)
	}
	text := strings.TrimSpace(a.Text)
	switch {
	case text == "":
		return fail(`The follow-up is empty: message_subagent takes {"subagent": "sub_…", "text": "..."}.`)
	case len([]rune(text)) > chattools.MaxPrompt:
		return fail(fmt.Sprintf("The follow-up is longer than %d characters.", chattools.MaxPrompt))
	}
	child, err := s.store.GetSession(sub.Child)
	if err != nil {
		return fail("The chat of this subagent is gone: start a new one (" + chattools.StartSubagent + ").")
	}
	now := s.subs.now().UnixMilli()
	// A report of the job before that has reached nobody yet goes with this
	// call's answer, rather than being lost to the new job.
	var pending *store.Subagent
	sub, err = s.store.UpdateSubagent(sub.ID, func(x *store.Subagent) error {
		pending = nil
		if x.Undelivered() {
			before := *x
			pending = &before
		}
		x.State, x.Jobs, x.TurnAt, x.EndedAt = store.SubagentRunning, x.Jobs+1, now, 0
		x.Report, x.Error, x.Delivered, x.DeliveredAt = "", "", "", 0
		return nil
	})
	if err != nil {
		return fail(err.Error())
	}
	if child.Status != store.StatusBackground {
		_ = s.store.SetSessionStatus(child.ID, store.StatusBackground)
	}
	p, err := s.chats.peer(child.ID)
	if err != nil {
		return fail(err.Error())
	}
	one, cancel := context.WithTimeout(ctx, createTimeout)
	defer cancel()
	code, answer := p.command(one, agenthost.Command{Op: agenthost.OpSend, ClientID: fmt.Sprintf("subagent-%s-job-%d", sub.ID, sub.Jobs),
		Text: text, Notice: agent.NoticeSubagentJob, Note: chattools.FollowUpNote,
		Reason: fmt.Sprintf("A follow-up from the agent of “%s”.", row.Title),
		Sender: &agent.Sender{Chat: row.ID, Title: row.Title, Harness: row.Harness, Subagent: sub.ID, Job: sub.Jobs}})
	if code >= 300 && code != http.StatusAccepted {
		msg := fmt.Sprint(answer["error"])
		s.endJob(ctx, sub.ID, sub.Jobs, store.SubagentFailed, "", "The follow-up could not be sent: "+msg)
		// The call says so: no message says it again.
		_, _ = s.store.UpdateSubagent(sub.ID, func(x *store.Subagent) error {
			if x.Jobs == sub.Jobs && x.Undelivered() {
				x.Delivered, x.DeliveredAt = store.DeliveredTool, s.subs.now().UnixMilli()
			}
			return nil
		})
		return fail("The follow-up could not be sent: " + msg)
	}
	s.subs.poke()
	s.events.poke()
	out := fmt.Sprintf("Sent to %s “%s”. Its new report reaches you once: call %s when you need it "+
		"now; otherwise go on or end your turn, and it arrives as a message.", sub.ID, sub.Title, chattools.WaitSubagents)
	if pending != nil {
		out += "\n\nThe report of its job before, which had not reached you yet:\n\n" + s.reportText(pending, false)
	}
	return chattools.Response{Text: out}
}

// stopSubagentTool is stop_subagent.
func (s *Server) stopSubagentTool(ctx context.Context, row *store.Session, a subArgs) chattools.Response {
	sub, refused := s.ownSubagent(row, a.Subagent)
	if refused != "" {
		return chattools.Response{Text: refused, Error: true}
	}
	if !sub.Running() {
		return chattools.Response{Text: fmt.Sprintf("%s “%s” is %s already: nothing to stop.", sub.ID, sub.Title, sub.State)}
	}
	why := "Stopped by the agent that started it."
	if r := flat(a.Reason); r != "" {
		why += " " + r
	}
	sub = s.stopSubagent(ctx, sub.ID, store.SubagentStopped, why, store.DeliveredNobody)
	out := fmt.Sprintf("Stopped %s “%s”. No report follows.", sub.ID, sub.Title)
	if sub.Report != "" {
		out += " What it said last:\n\n" + sub.Report
	}
	return chattools.Response{Text: out}
}

// stopSubagent stops a subagent's job: its turn is interrupted and its host
// goes, and the job ends in state. delivered is what the agent that started it is to hear of it:
// DeliveredNobody when it stopped it itself, "" to be told by a message.
func (s *Server) stopSubagent(ctx context.Context, id, state, why, delivered string) store.Subagent {
	sub, err := s.store.GetSubagent(id)
	if err != nil {
		return sub
	}
	if p, err := s.chats.peer(sub.Child); err == nil {
		p.mu.Lock()
		running := p.brief.Summary.TurnRunning
		p.mu.Unlock()
		if running {
			one, cancel := context.WithTimeout(ctx, 10*time.Second)
			_, _ = p.command(one, agenthost.Command{Op: agenthost.OpInterrupt, ClientID: "subagent-stop-" + sub.Child})
			cancel()
		}
		if err := s.store.ClearOutbox(sub.Child); err != nil {
			log.Printf("subagents: chat %s: could not clear its outbox: %v", sub.Child, err)
		}
		one, cancel := context.WithTimeout(ctx, 10*time.Second)
		p.stopHost(one)
		cancel()
	}
	s.endJob(ctx, id, sub.Jobs, state, s.subReport(sub.Child), why)
	if delivered != "" {
		_, _ = s.store.UpdateSubagent(id, func(x *store.Subagent) error {
			if x.Undelivered() {
				x.Delivered, x.DeliveredAt = delivered, s.subs.now().UnixMilli()
			}
			return nil
		})
	}
	s.subs.poke()
	now, _ := s.store.GetSubagent(id)
	return now
}

// listSubagents is list_subagents.
func (s *Server) listSubagents(row *store.Session) chattools.Response {
	subs, err := s.store.ListSubagents()
	if err != nil {
		return chattools.Response{Text: err.Error(), Error: true}
	}
	var b strings.Builder
	now := s.subs.now()
	for _, sub := range subs {
		if sub.Chat != row.ID {
			continue
		}
		fmt.Fprintf(&b, "- %s “%s” on %s: ", sub.ID, sub.Title, s.agentWords(sub.Harness, sub.Model, sub.Effort))
		switch {
		case sub.Running():
			fmt.Fprintf(&b, "running for %s", spanWords(int64(now.Sub(time.UnixMilli(sub.TurnAt))/time.Second), false))
		case sub.Delivered == store.DeliveredTool:
			b.WriteString(sub.State + "; its report reached you as a wait's answer")
		case sending(&sub):
			b.WriteString(sub.State + "; its report is on its way to you as a message")
		case sub.Delivered == store.DeliveredMessage:
			b.WriteString(sub.State + "; its report reached you as a message")
		case sub.Delivered == store.DeliveredNobody:
			b.WriteString(sub.State)
		default:
			b.WriteString(sub.State + "; its report is on its way to you (" + chattools.WaitSubagents + " takes it now)")
		}
		if sub.Jobs > 1 {
			fmt.Fprintf(&b, "; %d jobs", sub.Jobs)
		}
		b.WriteString("\n")
	}
	if b.Len() == 0 {
		return chattools.Response{Text: "This chat has started no subagent."}
	}
	return chattools.Response{Text: "Your subagents, oldest first:\n" + b.String()}
}

/* ------------------------------------------------------- the clock */

// look looks at a running subagent: a job whose turn ended is put down with
// its report; one past its time is stopped.
func (sc *subClock) look(ctx context.Context, id string) {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	srv := sc.srv
	sub, err := srv.store.GetSubagent(id)
	if err != nil || !sub.Running() {
		return
	}
	row, err := srv.store.GetSession(sub.Child)
	if errors.Is(err, store.ErrNotFound) {
		// A subagent being started has its document before its chat.
		if sub.Jobs == 1 && sc.now().Sub(time.UnixMilli(sub.TurnAt)) < time.Minute {
			return
		}
		srv.endJob(ctx, id, sub.Jobs, store.SubagentStopped, "", "Its chat was deleted.")
		return
	}
	if err != nil {
		return
	}
	age := sc.now().Sub(time.UnixMilli(sub.TurnAt))
	if age > sc.jobLimit {
		srv.stopSubagent(ctx, id, store.SubagentFailed, fmt.Sprintf("It was still working after %s and was stopped.", sc.jobLimit), "")
		return
	}
	p, err := srv.chats.peer(row.ID)
	if err != nil {
		return
	}
	sum := p.summary()
	if !sum.Asked {
		// A host that could not be started, or an agent whose CLI did not
		// start (a sign-in it cannot use, a state it cannot open), says so
		// soon: it will not take the job up later either.
		failed := p.hostFailure()
		if failed == "" && sum.Process == agent.ProcessFailed {
			_ = p.view(func(proj *agent.Projection) { failed = proj.ProcessDetail })
			if failed == "" {
				failed = "Its agent could not be started."
			}
		}
		if age > sc.startLimit || failed != "" && age > sc.hostFailLimit {
			why := "Its agent did not take up the job."
			if failed != "" {
				why += " " + failed
			}
			srv.endJob(ctx, id, sub.Jobs, store.SubagentFailed, "", why)
		}
		return
	}
	if sum.Process == agent.ProcessFailed && !sum.TurnRunning && sum.LastAt > 0 &&
		sc.now().Sub(time.UnixMilli(sum.LastAt)) > sc.hostFailLimit && sum.LastOutcome == "" {
		why := "Its agent stopped working."
		if detail := p.hostFailure(); detail != "" {
			why += " " + detail
		}
		srv.endJob(ctx, id, sub.Jobs, store.SubagentFailed, srv.runSummary(row.ID), why)
		return
	}
	if sum.TurnRunning || sum.Queued > 0 || sum.LastOutcome == "" {
		return
	}
	// The turn that ended must be this job's: one that ended before the
	// job was sent is the job before.
	var lastEnded int64
	_ = p.view(func(proj *agent.Projection) {
		if proj.LastTurn != nil {
			lastEnded = proj.LastTurn.EndedAt
		}
	})
	if lastEnded > 0 && lastEnded < sub.TurnAt {
		if age > sc.startLimit {
			srv.endJob(ctx, id, sub.Jobs, store.SubagentFailed, "", "Its agent did not take up the job.")
		}
		return
	}
	// Background work of its agent's (a shell, its own subagent) may still
	// end the job: it goes on until that is done, within its time.
	if sum.LastOutcome == agent.OutcomeCompleted && (sum.Tasks > 0 || sum.Agents > 0) {
		return
	}
	// So may a turn it scheduled for itself (Claude Code's ScheduleWakeup,
	// "I'll look again in 5 minutes") that is due within its time: its
	// answer now is no report yet. A cron job with no next time says
	// nothing of when, and holds nothing.
	if sum.LastOutcome == agent.OutcomeCompleted && sum.Schedules > 0 && sum.WakesAt > 0 &&
		sum.WakesAt <= sub.TurnAt+sc.jobLimit.Milliseconds() {
		return
	}
	if pending, err := srv.store.Outbox(row.ID); err != nil || len(pending) > 0 {
		return
	}
	switch sum.LastOutcome {
	case agent.OutcomeCompleted:
		srv.endJob(ctx, id, sub.Jobs, store.SubagentDone, srv.subReport(row.ID), "")
	case agent.OutcomeInterrupted:
		srv.endJob(ctx, id, sub.Jobs, store.SubagentStopped, srv.subReport(row.ID), "Its turn was stopped.")
	case agent.OutcomeFailed:
		if srv.willRetry(row.ID) {
			return
		}
		srv.endJob(ctx, id, sub.Jobs, store.SubagentFailed, srv.subReport(row.ID), srv.runFailure(row.ID))
	case agent.OutcomeLimited:
		if ended := sum.LastAt; ended > 0 && sc.now().Sub(time.UnixMilli(ended)) < sc.limitGrace {
			return
		}
		brief, _ := srv.chats.briefOfChat(row.ID)
		why := "A usage limit stopped it, and no other account had room."
		if brief.Limit != nil && brief.Limit.RenewsAt > 0 {
			why += " The limit renews " + time.UnixMilli(brief.Limit.RenewsAt).Format("2006-01-02 15:04") + "."
		}
		srv.endJob(ctx, id, sub.Jobs, store.SubagentFailed, srv.subReport(row.ID), why)
	}
}

// subReport is what a subagent's agent answered in its last turn, cut to
// what a report may be.
func (s *Server) subReport(chatID string) string {
	p, err := s.chats.peer(chatID)
	if err != nil {
		return ""
	}
	var out string
	_ = p.view(func(proj *agent.Projection) {
		if proj.LastTurn != nil {
			out = turnAnswer(proj, proj.LastTurn.ID)
		}
	})
	if r := []rune(out); len(r) > chattools.MaxReport {
		out = string(r[:chattools.MaxReport]) + "\n\n[… the report goes on; it was cut here]"
	}
	return out
}

// endJob puts a subagent's job (its number job) down as ended, with its report or why it did
// not end well; one that is not running is left as it is. Its chat is filed
// done and its agent put to rest.
func (s *Server) endJob(ctx context.Context, id string, job int, state, report, why string) {
	at := s.subs.now().UnixMilli()
	sub, err := s.store.UpdateSubagent(id, func(x *store.Subagent) error {
		// Only the job that was looked at: a follow-up sent meanwhile is
		// the next job, which its own turn ends.
		if !x.Running() || x.Jobs != job {
			return errNotDue
		}
		x.State, x.EndedAt, x.Report, x.Error = state, at, strings.TrimSpace(report), strings.TrimSpace(why)
		x.Delivered, x.DeliveredAt = "", 0
		return nil
	})
	if err != nil {
		return
	}
	log.Printf("subagents: %s ended job %d: %s %s", id, sub.Jobs, state, why)
	if state != store.SubagentDone {
		// A job that failed or stopped before its agent took it up stays
		// unsent: a later host would run it while the job says it ended,
		// and its report would reach nobody. Only this job's message goes;
		// a follow-up sent meanwhile is the next job's.
		if err := s.store.DeleteOutbox(sub.Child, fmt.Sprintf("subagent-%s-job-%d", sub.ID, job)); err != nil {
			log.Printf("subagents: chat %s: could not drop the job's message: %v", sub.Child, err)
		}
	}
	if row, err := s.store.GetSession(sub.Child); err == nil {
		if row.Status != store.StatusDone {
			if err := s.store.SetSessionStatus(sub.Child, store.StatusDone); err != nil {
				log.Printf("subagents: chat %s: could not file it done: %v", sub.Child, err)
			}
		}
		s.chats.park(sub.Child)
	}
	s.subs.poke()
	s.events.poke()
}

// deliver sends a subagent's report nobody has into the chat that started
// it, as a message from the subagent; a failure or a stop is Socrates' word.
func (sc *subClock) deliver(ctx context.Context, id string) {
	srv := sc.srv
	// Claimed before it is sent, with no time yet: a call that waits for it
	// meanwhile does not take it too, and a send cut short by a restart is
	// made again at the next pass (its client id makes it one message).
	sub, err := srv.store.UpdateSubagent(id, func(x *store.Subagent) error {
		if !x.Undelivered() && !sending(x) || sc.waitedFor(id) {
			return errNotDue
		}
		x.Delivered, x.DeliveredAt = store.DeliveredMessage, 0
		return nil
	})
	if err != nil {
		return
	}
	who := srv.agentWords(sub.Harness, sub.Model, sub.Effort)
	var text, note, reason string
	switch sub.State {
	case store.SubagentDone:
		text = sub.Report
		if strings.TrimSpace(text) == "" {
			text = "(The subagent ended its turn without a report.)"
		}
		reason = fmt.Sprintf("The report of the subagent “%s”.", sub.Title)
		note = fmt.Sprintf("This message is not from your person: it is the report of your subagent %s “%s” (%s), "+
			"the final answer of its job. Go on with what your person asked of you, using it; tell them what they need "+
			"to know. A follow-up goes to it with %s.\nThe report, in the subagent's words:",
			sub.ID, sub.Title, who, chattools.MessageSub)
	default:
		text = fmt.Sprintf("The subagent “%s” (%s) %s: %s", sub.Title, who, sub.State, strings.TrimSpace(sub.Error))
		if sub.Report != "" {
			text += "\n\nWhat it said last:\n\n" + sub.Report
		}
		reason = fmt.Sprintf("The subagent “%s” %s.", sub.Title, sub.State)
		note = fmt.Sprintf("This message is from Socrates, not from your person: your subagent %s “%s” (%s) %s "+
			"without a report. Decide what is best for what your person asked: start it again (perhaps on another model "+
			"or agent), do the job yourself, or tell your person.\nWhat Socrates says:", sub.ID, sub.Title, who, sub.State)
	}
	code, msg := srv.tellChat(ctx, sub.Chat, &chatMessageBody{
		ClientID: fmt.Sprintf("subagent-%s-job-%d-report", sub.ID, sub.Jobs), Text: text,
		Notice: agent.NoticeSubagentReport, Reason: reason, Note: note,
		Sender: &agent.Sender{Chat: sub.Child, Title: sub.Title, Harness: sub.Harness, Subagent: sub.ID, Model: sub.Model},
	}, false)
	if code >= 300 && code != http.StatusAccepted {
		log.Printf("subagents: %s: its report did not reach chat %s: %s", sub.ID, sub.Chat, msg)
		if code == http.StatusNotFound {
			_, _ = srv.store.UpdateSubagent(id, func(x *store.Subagent) error {
				x.Delivered = store.DeliveredNobody
				return nil
			})
		} else {
			// Tried again at the next pass.
			_, _ = srv.store.UpdateSubagent(id, func(x *store.Subagent) error {
				if sending(x) {
					x.Delivered, x.DeliveredAt = "", 0
				}
				return nil
			})
		}
		return
	}
	_, _ = srv.store.UpdateSubagent(id, func(x *store.Subagent) error {
		if sending(x) && x.Jobs == sub.Jobs {
			x.DeliveredAt = sc.now().UnixMilli()
		}
		return nil
	})
	srv.events.poke()
}

// sending is whether a subagent's report was claimed for a message that has
// not been sent yet.
func sending(x *store.Subagent) bool {
	return !x.Running() && x.Delivered == store.DeliveredMessage && x.DeliveredAt == 0
}

/* ------------------------------------------- chats that are deleted */

// subagentsOfDeletedChat ends what a deleted chat leaves: the subagents it
// started are stopped and go with their chats. A subagent's own chat that
// is deleted leaves its document stopped, for its parent to hear of.
func (s *Server) subagentsOfDeletedChat(ctx context.Context, chatID string) {
	subs, err := s.store.ListSubagents()
	if err != nil {
		return
	}
	for _, sub := range subs {
		if sub.Chat != chatID {
			continue
		}
		s.removeSubagent(ctx, &sub)
	}
}

// removeSubagent stops a subagent, deletes its chat and its document.
func (s *Server) removeSubagent(ctx context.Context, sub *store.Subagent) {
	if sub.Running() {
		s.stopSubagent(ctx, sub.ID, store.SubagentStopped, "The chat that started it was deleted.", store.DeliveredNobody)
	}
	if _, err := s.store.GetSession(sub.Child); err == nil {
		if err := s.deleteSession(ctx, sub.Child); err != nil {
			log.Printf("subagents: %s: could not delete its chat: %v", sub.ID, err)
		} else {
			s.hub.endSession(sub.Child, "This subagent was deleted.")
		}
	}
	if err := s.store.DeleteSubagent(sub.ID); err != nil {
		log.Printf("subagents: %s: could not delete it: %v", sub.ID, err)
	}
}

// pruneSubagents keeps a chat's last subsKept subagents; older ones that
// ended and were delivered go, with their chats.
func (s *Server) pruneSubagents(ctx context.Context, chatID string) {
	subs, err := s.store.ListSubagents()
	if err != nil {
		return
	}
	var mine []store.Subagent
	for _, sub := range subs {
		if sub.Chat == chatID {
			mine = append(mine, sub)
		}
	}
	for i := 0; i < len(mine)-subsKept; i++ {
		if mine[i].Running() || mine[i].Undelivered() {
			continue
		}
		s.removeSubagent(ctx, &mine[i])
	}
}

// hasRunningSubagents says whether a chat started a subagent that still
// works, or one whose report has not reached it.
func (s *Server) hasRunningSubagents(chatID string) bool {
	subs, err := s.store.ListSubagents()
	if err != nil {
		return false
	}
	for _, sub := range subs {
		if sub.Chat == chatID && (sub.Running() || sub.Undelivered()) {
			return true
		}
	}
	return false
}

/* ------------------------------------------------------- the page */

// subagentView is a subagent as the page shows it.
type subagentView struct {
	ID        string `json:"id"`
	Chat      string `json:"chat"`
	Child     string `json:"child"`
	ChildGone bool   `json:"child_gone,omitempty"`
	Title     string `json:"title"`
	Harness   string `json:"harness"`
	Agent     string `json:"agent"`
	Model     string `json:"model,omitempty"`
	Effort    string `json:"effort,omitempty"`
	State     string `json:"state"`
	Jobs      int    `json:"jobs"`
	CreatedAt int64  `json:"created_at"`
	TurnAt    int64  `json:"turn_at"`
	EndedAt   int64  `json:"ended_at,omitempty"`
	Error     string `json:"error,omitempty"`
	Delivered string `json:"delivered,omitempty"`
}

func (s *Server) viewSubagent(sub *store.Subagent, chats map[string]bool) subagentView {
	return subagentView{
		ID: sub.ID, Chat: sub.Chat, Child: sub.Child, ChildGone: chats != nil && !chats[sub.Child], Title: sub.Title,
		Harness: sub.Harness, Agent: s.harnessLabel(sub.Harness), Model: sub.Model, Effort: sub.Effort, State: sub.State,
		Jobs: sub.Jobs, CreatedAt: sub.CreatedAt, TurnAt: sub.TurnAt, EndedAt: sub.EndedAt, Error: sub.Error,
		Delivered: sub.Delivered,
	}
}

// subagentsByChat is every subagent in its list view, by the chat that
// started it, newest last.
func (s *Server) subagentsByChat(rows []store.Session) map[string][]subagentView {
	subs, err := s.store.ListSubagents()
	if err != nil || len(subs) == 0 {
		return nil
	}
	chats := map[string]bool{}
	for i := range rows {
		chats[rows[i].ID] = true
	}
	out := map[string][]subagentView{}
	for i := range subs {
		out[subs[i].Chat] = append(out[subs[i].Chat], s.viewSubagent(&subs[i], chats))
	}
	return out
}

// handleStopSubagent is the person's Stop of a subagent: the agent that
// started it hears of it by a message.
func (s *Server) handleStopSubagent(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sub, err := s.store.GetSubagent(id)
	if err != nil {
		writeError(w, http.StatusNotFound, "there is no such subagent")
		return
	}
	if !sub.Running() {
		writeError(w, http.StatusConflict, "the subagent is not running")
		return
	}
	sub = s.stopSubagent(r.Context(), id, store.SubagentStopped, "The person stopped it.", "")
	writeJSON(w, http.StatusOK, map[string]any{"subagent": s.viewSubagent(&sub, nil)})
}
