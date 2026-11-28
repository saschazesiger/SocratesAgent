package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"strings"

	"github.com/saschazesiger/SocratesAgent/internal/agent"
	"github.com/saschazesiger/SocratesAgent/internal/agent/askuser"
	"github.com/saschazesiger/SocratesAgent/internal/agent/chattools"
	"github.com/saschazesiger/SocratesAgent/internal/agenthost"
	"github.com/saschazesiger/SocratesAgent/internal/mcpserver"
	"github.com/saschazesiger/SocratesAgent/internal/store"
	"github.com/saschazesiger/SocratesAgent/internal/vault"
)

// An agent asks for an MCP server its chat has switched off (MCP.md, "Asking
// for a server that is off"):
//
//  1. Its instructions list the chat's servers that are off (mcpOffers, in
//     chattools.Endpoint.MCP when the host is launched), and it has
//     request_mcp_server while there are any.
//  2. request_mcp_server puts Socrates' own question into the person's
//     queue (requestMCP): an ask the host journals like an ask_user one,
//     whose payload names the server and carries the server's seal
//     (askuser.Payload.MCP, MCPSeal), so that no question the agent writes
//     can pass for one.
//  3. The person's yes switches the server on in the chat, as its switch in
//     ⋮ → MCP servers… does (approvedMCP, switchOnMCP), and the answer goes
//     to the host with Command.MCP: a CLI started without the server parks
//     as soon as it is idle, and the next one, started with it, gets the
//     answer as it starts (AGENT-HOST.md §4.4).

// mcpOffers is the MCP servers a chat has switched off, by the choices
// given, which its agent may ask for: every one it may have and does not,
// except a built-in server that needs an account Admin has not added.
func (s *Server) mcpOffers(row *store.Session, choices map[string]bool) []chattools.MCPOffer {
	folder, _ := agent.ReadFolderMCP(row.Workdir)
	list, _ := agent.ChatMCP(s.sharedMCP(s.Settings(), ""), folder, choices)
	var out []chattools.MCPOffer
	for _, v := range s.mcpViews(list) {
		if v.On || !s.mcpUsable(v.Name, v.From) {
			continue
		}
		out = append(out, chattools.MCPOffer{Name: v.Name, Title: v.Title, Description: v.Description})
	}
	return out
}

// mcpUsable is whether a server can work once switched on: a built-in one
// that keeps accounts needs one.
func (s *Server) mcpUsable(name, from string) bool {
	if from != agent.MCPFromSocrates {
		return true
	}
	b := s.mcp.Get(name)
	if b == nil {
		return false
	}
	if _, keeps := b.(mcpserver.Accounts); keeps {
		return len(s.mcp.Accounts(name)) > 0
	}
	return true
}

// mcpRequestUsage is how request_mcp_server is called, for a call that got
// it wrong.
const mcpRequestUsage = chattools.RequestMCP + ` takes {"name": "the server's name", "reason": "what you would use it for"}.`

// requestMCP is request_mcp_server: the question to the person whether the
// chat may have one of its servers that are off.
func (t *chatToolServer) requestMCP(ctx context.Context, row *store.Session, args json.RawMessage) chattools.Response {
	s := t.srv
	var a map[string]any
	_ = json.Unmarshal(args, &a)
	name := strings.TrimSpace(toolArg(a, "name", "server", "mcp", "mcp_server", "id"))
	reason := strings.TrimSpace(toolArg(a, "reason", "why", "purpose", "use", "text"))
	offers := s.mcpOffers(row, readMCPChoices(row.Options))
	if name == "" {
		return chattools.Response{Text: "Which MCP server? " + mcpRequestUsage + offerList(offers), Error: true}
	}
	var offer *chattools.MCPOffer
	for i := range offers {
		if offers[i].Name == name {
			offer = &offers[i]
		}
	}
	if offer == nil {
		if s.mcpOn(row, name) {
			return chattools.Response{Text: "The MCP server `" + name + "` is switched on in this chat already. If its tools " +
				"are not among yours, it was switched on after you started: they come with the person's next message."}
		}
		return chattools.Response{Text: "This chat has no MCP server `" + name + "` that is off and could be switched on." +
			offerList(offers), Error: true}
	}
	if reason == "" {
		return chattools.Response{Text: "Say what you would use `" + name + "` for: the person reads it with the question. " +
			mcpRequestUsage, Error: true}
	}
	if r := []rune(reason); len(r) > chattools.MaxReason {
		reason = string(r[:chattools.MaxReason]) + "…"
	}
	p, err := s.chats.peer(row.ID)
	if err != nil {
		return chattools.Response{Text: "The question could not be put: " + err.Error(), Error: true}
	}
	// One question per server: an open one is not asked again, and a no
	// stands for the chat.
	var open, refused string
	_ = p.view(func(proj *agent.Projection) { open, refused = mcpAsked(proj, name) })
	switch {
	case open != "":
		return chattools.Response{Text: "Question " + open + " already asks the person to switch on `" + name + "`; it is " +
			"still open. Go on with the work that does not need it."}
	case refused != "":
		return chattools.Response{Text: "The person said no to switching on `" + name + "` in this chat (question " + refused +
			"). Do the work without it; if it cannot be done without it, tell the person.", Error: true}
	}
	payload, err := s.mcpQuestion(row, *offer, reason)
	if err != nil {
		return chattools.Response{Text: "The question could not be put: " + err.Error(), Error: true}
	}
	p.mu.Lock()
	old := p.conn != nil && p.conn.Hello.Proto < agenthost.QuestionsProtocol
	p.mu.Unlock()
	if old {
		return chattools.Response{Text: "This chat's agent host is of an older build and cannot put the question. Ask the " +
			"person with ask_user to switch on `" + name + "` in the chat's ⋮ → MCP servers….", Error: true}
	}
	var id [8]byte
	_, _ = rand.Read(id[:])
	reply, queued, err := p.submit(ctx, agenthost.Command{Op: agenthost.OpAsk, ClientID: "mcp-request-" + hex.EncodeToString(id[:]),
		Payload: payload.JSON(), Via: agent.ViaMessage})
	switch {
	case err != nil:
		return chattools.Response{Text: "The question could not be put: " + err.Error(), Error: true}
	case queued:
		return chattools.Response{Text: "The question whether `" + name + "` may be switched on is on its way to the person. " +
			mcpWaitText}
	case reply.fail != nil:
		return chattools.Response{Text: "The question could not be put: " + reply.fail.Msg, Error: true}
	}
	s.events.poke()
	return chattools.Response{Text: "Question " + reply.ack.AskID + " asks the person to switch on `" + name + "` for this chat. " +
		mcpWaitText}
}

// mcpWaitText is what request_mcp_server tells the agent to do once it has
// asked.
const mcpWaitText = "Their answer arrives by itself as a message, maybe hours from now: do not wait for it and do not check " +
	"for it. With a yes, Socrates switches the server on and starts you again on this conversation once you are idle, so " +
	"its tools are there when the answer arrives; nothing of the conversation is lost. Now go on with all the work that " +
	"does not need it. When only work that needs it is left, end your turn with a short summary of what is done and what " +
	"waits for the server."

// offerList is the servers that may be asked for, for a call that named
// none or another.
func offerList(offers []chattools.MCPOffer) string {
	if len(offers) == 0 {
		return " This chat has no MCP server switched off that could be."
	}
	names := make([]string, len(offers))
	for i, o := range offers {
		names[i] = "`" + o.Name + "`"
	}
	return " Those you may ask for: " + strings.Join(names, ", ") + "."
}

// mcpOn is whether name is on in the chat, by its choices or its default.
func (s *Server) mcpOn(row *store.Session, name string) bool {
	folder, _ := agent.ReadFolderMCP(row.Workdir)
	list, _ := agent.ChatMCP(s.sharedMCP(s.Settings(), ""), folder, readMCPChoices(row.Options))
	for _, c := range list {
		if c.Name == name {
			return c.On
		}
	}
	return false
}

// mcpAsked is the open request_mcp_server question for name in a chat's
// journal, and the last one the person said no to.
func mcpAsked(proj *agent.Projection, name string) (open, refused string) {
	for _, a := range proj.Asks {
		p := askuser.Decode(a.Payload)
		if p == nil || p.MCP != name {
			continue
		}
		switch {
		case !a.Answered && !a.Closed:
			open = a.ID
		case a.Answered && !askuser.MCPApproved(p, a.Answer):
			refused = a.ID
		case a.Answered:
			refused = ""
		}
	}
	return open, refused
}

// mcpQuestion is the question whether the chat may have offer: what it is,
// what the agent wants it for, and what a yes does, sealed (mcpSeal).
func (s *Server) mcpQuestion(row *store.Session, offer chattools.MCPOffer, reason string) (askuser.Payload, error) {
	label := "`" + offer.Name + "`"
	if offer.Title != "" && offer.Title != offer.Name {
		label = offer.Title + " (`" + offer.Name + "`)"
	}
	var ctx strings.Builder
	ctx.WriteString("The agent of this chat asks for an MCP server that is switched off here.\n\n")
	ctx.WriteString("**What it wants it for:** " + reason + "\n\n")
	if offer.Description != "" {
		ctx.WriteString("**What the server is:** " + offer.Description + "\n\n")
	}
	ctx.WriteString("With your yes, Socrates switches it on for this chat only, as its switch in ⋮ → *MCP servers…* does, " +
		"and starts the agent again on the same conversation once it is idle, so that it has the server's tools with " +
		"your answer. It stays on in this chat until you switch it off there. A no keeps it off, and the agent does " +
		"without it.")
	q := askuser.Question{
		ID: "q1", Header: "MCP server", Kind: askuser.KindSingle, Required: true,
		Question: "May the agent switch on the MCP server " + label + " for this chat?",
		Context:  ctx.String(),
		Options: []askuser.Option{
			{ID: askuser.MCPOn, Label: "Switch it on", Description: "For this chat; the agent gets its tools with your answer"},
			{ID: askuser.MCPOff, Label: "Keep it off", Description: "The agent does the work without it"},
		},
	}
	if b := s.mcp.Get(offer.Name); b != nil {
		var tools strings.Builder
		for _, t := range b.Tools() {
			line := t.Title
			if line == "" {
				line, _, _ = strings.Cut(t.Description, ". ")
			}
			fmt.Fprintf(&tools, "- `%s`: %s\n", t.Name, strings.TrimSuffix(strings.TrimSpace(line), "."))
		}
		if tools.Len() > 0 {
			q.Sections = []askuser.Section{{Title: "Its tools", Body: tools.String()}}
		}
	}
	p := askuser.Payload{Questions: []askuser.Question{q}, MCP: offer.Name,
		Blocks: "The work that needs the MCP server " + offer.Name + "."}
	seal, err := s.mcpSeal(row.ID, &p)
	if err != nil {
		return askuser.Payload{}, err
	}
	p.MCPSeal = seal
	return p, nil
}

// mcpSealObject is what a request's seal is made for.
func mcpSealObject(chatID string) string { return "mcp-request:" + chatID }

// mcpSealed is what a request's seal holds: the server, and a digest of the
// question the person reads, so that a seal copied onto another question
// does not hold.
func mcpSealed(p *askuser.Payload) []byte {
	h := sha256.New()
	h.Write([]byte(p.MCP))
	for _, q := range p.Questions {
		h.Write([]byte{0})
		h.Write([]byte(q.Question))
		h.Write([]byte{0})
		h.Write([]byte(q.Context))
	}
	return h.Sum(nil)
}

// mcpSeal seals a request's question with the data directory's key.
func (s *Server) mcpSeal(chatID string, p *askuser.Payload) (string, error) {
	keys, err := s.accounts.keys()
	if err != nil {
		return "", err
	}
	sealed, err := vault.Seal(keys.Key(), mcpSealObject(chatID), mcpSealed(p))
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(sealed), nil
}

// approvedMCP is the MCP server an answer switches on: the server of a
// request_mcp_server question this server sealed for the chat, when the
// answer says yes; "" for any other answer.
func (s *Server) approvedMCP(chatID string, ask *agent.Ask, answer json.RawMessage) string {
	if ask == nil {
		return ""
	}
	p := askuser.Decode(ask.Payload)
	if p == nil || p.MCP == "" || !askuser.MCPApproved(p, answer) {
		return ""
	}
	raw, err := base64.RawURLEncoding.DecodeString(p.MCPSeal)
	if err != nil {
		return ""
	}
	keys, err := s.accounts.keys()
	if err != nil {
		return ""
	}
	plain, err := vault.Open(keys.Key(), mcpSealObject(chatID), raw)
	if err != nil || string(plain) != string(mcpSealed(p)) {
		log.Printf("chats: %s: the question %s names the MCP server %s without Socrates' seal; its answer switches nothing on", chatID, ask.ID, p.MCP)
		return ""
	}
	return p.MCP
}

// switchOnMCP switches name on in the chat, as its switch in the MCP
// servers dialog does (handleChatMCP), and reports whether it may: a server
// the chat no longer has is not.
func (s *Server) switchOnMCP(row *store.Session, name string) bool {
	if !s.chatHasMCP(row, name) {
		return false
	}
	changed, err := s.store.UpdateChatOptions(row.ID, func(raw json.RawMessage) json.RawMessage {
		choices := readMCPChoices(raw)
		if choices == nil {
			choices = map[string]bool{}
		}
		choices[name] = true
		return withOption(raw, "mcp", choices)
	})
	if err != nil {
		log.Printf("chats: %s: could not switch on the MCP server %s: %v", row.ID, name, err)
		return false
	}
	if changed {
		s.events.poke()
	}
	return true
}
