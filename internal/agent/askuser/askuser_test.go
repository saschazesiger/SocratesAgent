package askuser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/saschazesiger/SocratesAgent/internal/agent/chattools"
	"github.com/saschazesiger/SocratesAgent/internal/testhome"
)

func TestMain(m *testing.M) { os.Exit(testhome.Main(m)) }

// fullCall is the call of REBUILD.md §5.1 with one question of every kind.
const fullCall = `{
  "title": "Deployment setup",
  "context": "We deploy **the API**.",
  "questions": [
    {"id": "db", "header": "Database", "question": "Which database should the service use?",
     "context": "Both work.", "kind": "single", "default": "pg",
     "options": [
       {"id": "pg", "label": "PostgreSQL", "description": "The default", "details": "**Pros**", "recommended": true},
       {"id": "sqlite", "label": "SQLite"}
     ]},
    {"id": "features", "header": "Features", "question": "Which features ship first?", "kind": "multi",
     "min": 1, "max": 9, "options": [{"id": "dark", "label": "Dark mode"}, {"id": "search", "label": "Search"}]},
    {"id": "name", "question": "What should the service be called?", "kind": "text", "required": false},
    {"id": "migrate", "header": "Migrations", "question": "Run the migrations on every deploy?", "kind": "confirm", "default": true},
    {"id": "replicas", "header": "Replicas", "question": "How many replicas?", "kind": "number", "min": 1, "max": 10,
     "default": 2, "allow_other": false, "allow_delegate": false}
  ]
}`

func mustParse(t *testing.T, call string) Payload {
	t.Helper()
	p, err := Parse(json.RawMessage(call))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	return p
}

// A call of every kind is normalised: defaults applied, the header filled
// from the question, a multi's max kept within its options, every default in
// its kind's own type.
func TestParseNormalisesAFullCall(t *testing.T) {
	p := mustParse(t, fullCall)
	if p.Title != "Deployment setup" || len(p.Questions) != 5 {
		t.Fatalf("payload %+v", p)
	}
	db := p.Questions[0]
	if db.Kind != KindSingle || !db.AllowOther || !db.AllowDelegate || !db.Required || string(db.Default) != `"pg"` ||
		!db.Options[0].Recommended || db.Options[0].Details != "**Pros**" {
		t.Fatalf("db %+v", db)
	}
	if f := p.Questions[1]; *f.Max != 2 || *f.Min != 1 {
		t.Fatalf("features min %v max %v", *f.Min, *f.Max)
	}
	if n := p.Questions[2]; n.Header != "What should the…" || n.Required {
		t.Fatalf("name %+v", n)
	}
	if m := p.Questions[3]; string(m.Default) != "true" {
		t.Fatalf("migrate default %s", m.Default)
	}
	if r := p.Questions[4]; r.AllowOther || r.AllowDelegate || string(r.Default) != "2" || *r.Min != 1 {
		t.Fatalf("replicas %+v", r)
	}
	// The payload as the ask event carries it reads back the same.
	if back := Decode(p.JSON()); back == nil || back.Questions[4].Header != "Replicas" {
		t.Fatalf("decoded %+v", back)
	}
}

// The shorthands models write are taken: options as plain labels or with a
// value for an id, a kind inferred from the options or named another way,
// allow_free_text for allow_other; a default that fits nothing is dropped.
func TestParseTakesTheShorthandsModelsWrite(t *testing.T) {
	p := mustParse(t, `{"questions":[
	  {"question":"Deploy now?","options":["Yes, now","Later"],"default":"tomorrow"},
	  {"question":"Which?","kind":"multiselect","options":[{"value":"a","label":"A"},{"value":"b","label":"B"}],"default":["b","x"]},
	  {"question":"Sure?","kind":"boolean","default":"yes"},
	  {"question":"Free","allow_free_text":false}]}`)
	q := p.Questions
	if q[0].ID != "q1" || q[0].Kind != KindSingle || q[0].Options[0].ID != "yes-now" || q[0].Default != nil {
		t.Fatalf("q1 %+v", q[0])
	}
	if q[1].Kind != KindMulti || q[1].Options[1].ID != "b" || string(q[1].Default) != `["b"]` {
		t.Fatalf("q2 %+v", q[1])
	}
	if q[2].Kind != KindConfirm || string(q[2].Default) != "true" {
		t.Fatalf("q3 %+v", q[2])
	}
	if q[3].Kind != KindText || q[3].AllowOther {
		t.Fatalf("q4 %+v", q[3])
	}
}

// A question without an id is called by its place, but never by an id the
// model gave another question.
func TestAnIdLeftOutNeverTakesOneGiven(t *testing.T) {
	p := mustParse(t, `{"questions":[{"question":"A"},{"id":"q1","question":"B"},{"question":"C"}]}`)
	var ids []string
	for _, q := range p.Questions {
		ids = append(ids, q.ID)
	}
	if strings.Join(ids, ",") != "q1_2,q1,q3" {
		t.Fatalf("ids %v", ids)
	}
}

// A call that cannot be asked is refused with everything that is wrong with
// it, so the model fixes it in one retry.
func TestParseSaysEverythingThatIsWrong(t *testing.T) {
	many := make([]string, 13)
	for i := range many {
		many[i] = `"o` + string(rune('a'+i)) + `"`
	}
	_, err := Parse(json.RawMessage(`{"questions":[
	  {"id":"a","question":"One","kind":"single"},
	  {"id":"a","question":"Two","kind":"text"},
	  {"id":"c","question":"Three","kind":"dropdown"},
	  {"id":"d","question":"Four","options":[` + strings.Join(many, ",") + `]},
	  {"id":"e","kind":"text"},
	  {"id":"f","question":"Six","kind":"confirm","options":["x"]}]}`))
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("err %v", err)
	}
	for _, want := range []string{`kind "single" needs options`, `the id "a" is used by another`, `kind "dropdown" is not one of`,
		"has 13 options", `question 5 ("e") has no question text`, `kind "confirm" takes no options`, "call ask_user again"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error does not say %q:\n%v", want, err)
		}
	}
	for _, call := range []string{`{}`, `{"questions":[]}`, `[1]`, `{"questions":"x"}`} {
		if _, err := Parse(json.RawMessage(call)); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err %v", call, err)
		}
	}
	qs := make([]string, MaxQuestions+1)
	for i := range qs {
		qs[i] = `{"question":"Q"}`
	}
	if _, err := Parse(json.RawMessage(`{"questions":[` + strings.Join(qs, ",") + `]}`)); err == nil || !strings.Contains(err.Error(), "at most 20") {
		t.Fatalf("21 questions: %v", err)
	}
}

// The schema the model sees is JSON and has the limits of §5.1.
// A call carries every text the person needs beside its questions: the
// steps to take before answering and sections of the agent's own, for the
// batch and for a question, in the shapes models write them.
func TestParseKeepsTheStepsAndSections(t *testing.T) {
	p, err := Parse(json.RawMessage(`{
	  "title": "Log in to the staging server",
	  "steps": ["Open https://staging.example.com", {"title": "Run the check", "command": "make smoke"}],
	  "sections": [
	    {"title": "What I tried", "body": "Three logins, all 401."},
	    {"title": "Careful", "text": "Do **not** use the prod password.", "tone": "danger", "open": true},
	    {"body": "untitled"}
	  ],
	  "questions": [{"id": "ok", "question": "Did the smoke test pass?", "kind": "confirm",
	    "steps": "Look at the last line", "sections": [{"title": "Log", "body": "` + "```\\nok\\n```" + `", "tone": "info"}]}]
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Steps) != 2 || p.Steps[0] != "Open https://staging.example.com" || p.Steps[1] != "Run the check\n\n`make smoke`" {
		t.Fatalf("steps = %q", p.Steps)
	}
	want := []Section{
		{Title: "What I tried", Body: "Three logins, all 401.", Tone: ToneNote},
		{Title: "Careful", Body: "Do **not** use the prod password.", Tone: ToneWarning, Open: true},
		{Title: "Details", Body: "untitled", Tone: ToneNote},
	}
	if fmt.Sprint(p.Sections) != fmt.Sprint(want) {
		t.Fatalf("sections = %+v", p.Sections)
	}
	q := p.Questions[0]
	if len(q.Steps) != 1 || q.Steps[0] != "Look at the last line" || len(q.Sections) != 1 || q.Sections[0].Tone != ToneInfo {
		t.Fatalf("question = %+v", q)
	}
	_, err = Parse(json.RawMessage(`{"steps": [""], "sections": [{"title": "x"}, 3], "questions": [{"question": "q"}]}`))
	for _, want := range []string{"steps: step 1 must be a non-empty string", "sections must be a list"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("error %v does not say %q", err, want)
		}
	}
	_, err = Parse(json.RawMessage(`{"sections": [{"title": "x"}], "questions": [{"question": "q"}]}`))
	if err == nil || !strings.Contains(err.Error(), "sections: section 1 has no body") {
		t.Fatalf("error = %v", err)
	}
}

func TestTheSchemaHasTheLimits(t *testing.T) {
	var s struct {
		Properties map[string]struct {
			MaxLength int `json:"maxLength"`
			MaxItems  int `json:"maxItems"`
			Enum      []string
		} `json:"properties"`
		Required []string `json:"required"`
	}
	if err := json.Unmarshal(Schema(), &s); err != nil {
		t.Fatal(err)
	}
	q := s.Properties
	if q["header"].MaxLength != MaxHeader || q["options"].MaxItems != MaxOptions || len(q["kind"].Enum) != 5 ||
		q["steps"].MaxItems != MaxSteps || q["sections"].MaxItems != MaxSections {
		t.Fatalf("schema %+v", q)
	}
	if _, batch := q["questions"]; batch || strings.Join(s.Required, ",") != "question,blocks" {
		t.Fatalf("the schema is not of one question: %+v %v", q, s.Required)
	}
}

// A call of one question (REBUILD.md §5.1) becomes a payload of that one
// question with blocks beside it; a call without blocks is the model's to fix.
func TestParseTakesOneQuestion(t *testing.T) {
	p := mustParse(t, `{"question":"Which database?","blocks":"The migration","header":"Database",
	  "options":[{"id":"pg","label":"PostgreSQL","recommended":true},{"label":"SQLite"}],"context":"We need one.",
	  "steps":["Open the console"],"sections":[{"title":"Tried","body":"both"}]}`)
	if p.Blocks != "The migration" || len(p.Questions) != 1 {
		t.Fatalf("payload %+v", p)
	}
	q := p.Questions[0]
	if q.ID != "q1" || q.Header != "Database" || q.Kind != KindSingle || len(q.Options) != 2 || q.Context != "We need one." ||
		len(q.Steps) != 1 || len(q.Sections) != 1 || !q.Required {
		t.Fatalf("question %+v", q)
	}
	_, err := Parse(json.RawMessage(`{"question":"Go?","kind":"maybe"}`))
	if err == nil || !strings.Contains(err.Error(), "blocks is missing") || !strings.Contains(err.Error(), `the question: kind "maybe"`) {
		t.Fatalf("error = %v", err)
	}
}

// The browser's answer (askdialog.js) reads back as §5.2: every question has
// an entry, selections name only the question's options, a confirm is a yes
// or no with its value, a number its value.
func TestReadAnswerNormalisesTheDialogsAnswer(t *testing.T) {
	p := mustParse(t, fullCall)
	a := ReadAnswer(&p, json.RawMessage(`{"answers":{
	  "db":{"selected":["sqlite","nope"],"other":null,"note":" keep it small ","delegated":false,"skipped":false},
	  "features":{"selected":[],"other":"Exports","note":null,"delegated":false,"skipped":false},
	  "migrate":{"selected":["no"],"other":null,"note":null,"delegated":false,"skipped":false},
	  "replicas":{"selected":[],"other":"3","value":3,"note":null,"delegated":false,"skipped":false}},
	  "general_note":"  ","follow_up":"Why SQLite at all?"}`))
	db := a.Answers["db"]
	if strings.Join(db.Selected, ",") != "sqlite" || *db.Note != "keep it small" || db.Skipped {
		t.Fatalf("db %+v", db)
	}
	if f := a.Answers["features"]; *f.Other != "Exports" || f.Skipped {
		t.Fatalf("features %+v", f)
	}
	if n := a.Answers["name"]; !n.Skipped || n.Selected == nil {
		t.Fatalf("name %+v", n)
	}
	if m := a.Answers["migrate"]; m.Selected[0] != "no" || string(m.Value) != "false" {
		t.Fatalf("migrate %+v", m)
	}
	if r := a.Answers["replicas"]; string(r.Value) != "3" || r.Other != nil {
		t.Fatalf("replicas %+v", r)
	}
	if a.GeneralNote != nil || *a.FollowUp != "Why SQLite at all?" {
		t.Fatalf("notes %+v", a)
	}
	// What the model gets: the JSON and what to do with the follow-up.
	result := ToolResult(&p, json.RawMessage(`{"answers":{"db":{"delegated":true}},"follow_up":"Why?"}`))
	if !strings.HasPrefix(result, `{"answers":{`) || !strings.Contains(result, "answer it first") ||
		!strings.Contains(result, "decide them yourself") {
		t.Fatalf("tool result %s", result)
	}
	var back Answer
	if err := json.Unmarshal([]byte(strings.SplitN(result, "\n", 2)[0]), &back); err != nil || !back.Answers["db"].Delegated {
		t.Fatalf("the result's JSON %v %+v", err, back)
	}
}

// Plain values are read as the answer itself, and a bare string as a note.
func TestReadAnswerTakesPlainValues(t *testing.T) {
	p := mustParse(t, fullCall)
	a := ReadAnswer(&p, json.RawMessage(`{"answers":{"db":"pg","features":["dark","search"],"name":"Atlas","migrate":true,"replicas":"4"}}`))
	if s := a.Answers["db"]; strings.Join(s.Selected, ",") != "pg" || s.Other != nil {
		t.Fatalf("db %+v", s)
	}
	if s := a.Answers["features"]; len(s.Selected) != 2 {
		t.Fatalf("features %+v", s)
	}
	if s := a.Answers["name"]; *s.Other != "Atlas" {
		t.Fatalf("name %+v", s)
	}
	if s := a.Answers["migrate"]; s.Selected[0] != "yes" {
		t.Fatalf("migrate %+v", s)
	}
	if s := a.Answers["replicas"]; string(s.Value) != "4" {
		t.Fatalf("replicas %+v", s)
	}
	if a := ReadAnswer(&p, json.RawMessage(`"just do it"`)); *a.GeneralNote != "just do it" || !a.Answers["db"].Skipped {
		t.Fatalf("bare %+v", a)
	}
}

// The message an answer becomes when the call is gone says what was asked,
// what was answered, and carries the answer as the tool would have returned
// it.
func TestMessageTextReadsAsTheAnswer(t *testing.T) {
	p := mustParse(t, fullCall)
	text := MessageText("", p.JSON(), json.RawMessage(`{"answers":{"db":{"selected":["pg"],"note":"16"},
	  "replicas":{"delegated":true}},"general_note":"ship it"}`))
	for _, want := range []string{"Answer to your earlier question (Deployment setup)", "1. Which database should the service use?",
		"PostgreSQL [pg] Note: 16", "You decide.", "(not answered)", "Note from the person: ship it", `"general_note":"ship it"`} {
		if !strings.Contains(text, want) {
			t.Errorf("the message does not say %q:\n%s", want, text)
		}
	}
	plan := MessageText("", json.RawMessage(`{"kind":"plan","plan":"x"}`), json.RawMessage(`{"decision":"keep_planning","note":"smaller"}`))
	if !strings.Contains(plan, "keep planning") || !strings.Contains(plan, "smaller") {
		t.Fatalf("plan %s", plan)
	}
	if other := MessageText("", json.RawMessage(`{"x":1}`), json.RawMessage(`"blue"`)); !strings.HasSuffix(other, "blue") {
		t.Fatalf("other %s", other)
	}
	one := mustParse(t, `{"question":"Which database?","blocks":"The migration","options":[{"id":"pg","label":"PostgreSQL"}]}`)
	text = MessageText("ask_1a2b3c4d", one.JSON(), json.RawMessage(`{"answers":{"q1":{"selected":["pg"]}}}`))
	for _, want := range []string{"The person answered your question ask_1a2b3c4d:", "Question: Which database?",
		"Answer: PostgreSQL [pg]", "What waited for it: The migration", `"q1":{"selected":["pg"]`} {
		if !strings.Contains(text, want) {
			t.Errorf("the message does not say %q:\n%s", want, text)
		}
	}
}

// Files the person attached go with the answer: a question's own, read as
// its answer when nothing else was given, and the whole answer's; the text
// names each by its path, and Files lists them all for the message.
func TestAnswerCarriesAttachedFiles(t *testing.T) {
	p := mustParse(t, fullCall)
	raw := json.RawMessage(`{"answers":{"db":{"selected":[],"attachments":[{"name":"shot.png","path":"/d/attachments/shot.png","mime":"image/png","size":4}]},
	  "replicas":{"attachments":[{"path":""}]}},"general_note":"see the log","attachments":[{"path":"/d/attachments/run.log"}]}`)
	a := ReadAnswer(&p, raw)
	if db := a.Answers["db"]; db.Skipped || len(db.Attachments) != 1 || db.Attachments[0].Name != "shot.png" {
		t.Fatalf("db %+v", db)
	}
	if r := a.Answers["replicas"]; !r.Skipped || r.Attachments != nil {
		t.Fatalf("a file without a path is no file: %+v", r)
	}
	if len(a.Attachments) != 1 || a.Attachments[0].Name != "run.log" {
		t.Fatalf("the answer's own %+v", a.Attachments)
	}
	if files := Files(&p, raw); len(files) != 2 || files[0].Path != "/d/attachments/shot.png" || files[1].Path != "/d/attachments/run.log" {
		t.Fatalf("files %+v", files)
	}
	text := MessageText("", p.JSON(), raw)
	for _, want := range []string{"Attached files: /d/attachments/shot.png", "Files the person attached: /d/attachments/run.log",
		"read them at their paths", `"attachments":[{"name":"run.log","path":"/d/attachments/run.log"}]`} {
		if !strings.Contains(text, want) {
			t.Errorf("the message does not say %q:\n%s", want, text)
		}
	}
	if result := ToolResult(&p, raw); !strings.Contains(result, `"path":"/d/attachments/shot.png"`) || !strings.Contains(result, "read them at their paths") {
		t.Fatalf("tool result %s", result)
	}
	if none := MessageText("", p.JSON(), json.RawMessage(`{"answers":{"db":{"selected":["pg"]}}}`)); strings.Contains(none, "attach") {
		t.Fatalf("an answer without files speaks of them:\n%s", none)
	}
}

// Codex's request_user_input becomes a payload and its answer the shape codex
// takes: the chosen labels, the person's words, a delegation, notes.
func TestRequestUserInputRoundTrip(t *testing.T) {
	p, ok := FromUserInput(json.RawMessage(`{"threadId":"t","turnId":"u","itemId":"call_1","questions":[
	  {"id":"color","header":"Color","question":"Which color should the button be?","isOther":true,"isSecret":false,
	   "options":[{"label":"Blue (Recommended)","description":"Matches the brand"},{"label":"Red","description":"Stands out"}]},
	  {"id":"token","header":"Token","question":"Paste the token","isOther":false,"isSecret":true,"options":null}],
	  "isBlocking":true}`))
	if !ok || p.Source != SourceUserInput || len(p.Questions) != 2 {
		t.Fatalf("payload %+v", p)
	}
	c := p.Questions[0]
	if c.Kind != KindSingle || !c.Options[0].Recommended || c.Options[0].ID != "Blue (Recommended)" || !c.AllowOther {
		t.Fatalf("color %+v", c)
	}
	if tok := p.Questions[1]; tok.Kind != KindText || !tok.Secret || !tok.AllowOther {
		t.Fatalf("token %+v", tok)
	}
	got, _ := json.Marshal(UserInputResult(&p, json.RawMessage(`{"answers":{
	  "color":{"selected":["Red"],"note":"darker"},"token":{"other":"s3cret"}},"general_note":"thanks"}`)))
	want := `{"answers":{"color":{"answers":["Red","Note: darker"]},"token":{"answers":["s3cret","Note from the person: thanks"]}}}`
	if string(got) != want {
		t.Fatalf("result\n got %s\nwant %s", got, want)
	}
	if _, ok := FromUserInput(json.RawMessage(`{"questions":[]}`)); ok {
		t.Fatal("an empty request was taken")
	}
}

func TestAsyncQuestionsBecomeAPayload(t *testing.T) {
	p, ok := FromAsync(json.RawMessage(`[{"title":"Should I also update the docs?","options":["Yes","No"]},{"title":"Anything else?"}]`))
	if !ok || p.Source != SourceAsync || p.Questions[0].Kind != KindSingle || p.Questions[0].Options[1].Label != "No" ||
		p.Questions[1].Kind != KindText || p.Questions[1].ID != "q2" {
		t.Fatalf("payload %+v", p)
	}
}

// An elicitation form becomes one question per field in its order, and the
// answer a value of the field's type for each one answered.
func TestElicitationRoundTrip(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","properties":{
	  "colour":{"type":"string","title":"Colour","description":"Your pick","enum":["red","green"],"enumNames":["Red","Green"]},
	  "count":{"type":"integer","minimum":1,"maximum":5},
	  "sure":{"type":"boolean","title":"Sure?"},
	  "tags":{"type":"array","items":{"anyOf":[{"const":"a","title":"A"},{"const":"b","title":"B"}]},"maxItems":2},
	  "notes":{"type":"string","title":"Notes"}},"required":["colour"]}`)
	p, ok := FromElicitation("lab", "Pick a colour.", schema, []string{"colour", "notes"})
	if !ok || p.Source != SourceElicitation || p.Title != "Pick a colour." || !strings.Contains(p.Context, "lab") {
		t.Fatalf("payload %+v", p)
	}
	var ids []string
	for _, q := range p.Questions {
		ids = append(ids, q.ID+":"+q.Kind)
	}
	if strings.Join(ids, ",") != "colour:single,notes:text,count:number,sure:confirm,tags:multi" {
		t.Fatalf("questions %v", ids)
	}
	if c := p.Questions[0]; !c.Required || c.AllowDelegate || c.Options[1].Label != "Green" || c.Options[1].ID != "green" {
		t.Fatalf("colour %+v", c)
	}
	action, content := ElicitationResult(&p, schema, json.RawMessage(`{"answers":{"colour":{"selected":["green"]},
	  "count":{"value":3.0},"sure":{"selected":["yes"]},"tags":{"selected":["b"]},"notes":{"other":"from the phone"}}}`))
	got, _ := json.Marshal(content)
	if action != "accept" || string(got) != `{"colour":"green","count":3,"notes":"from the phone","sure":true,"tags":["b"]}` {
		t.Fatalf("%s %s", action, got)
	}
	if action, _ := ElicitationResult(&p, schema, json.RawMessage(`{"answers":{},"follow_up":"why?"}`)); action != "decline" {
		t.Fatalf("nothing answered: %s", action)
	}
	empty := json.RawMessage(`{"type":"object","properties":{}}`)
	yes, ok := FromElicitation("lab", "Deploy now?", empty, nil)
	if !ok || len(yes.Questions) != 1 || yes.Questions[0].Kind != KindConfirm || yes.Questions[0].Question != "Deploy now?" {
		t.Fatalf("a form without fields: %+v", yes)
	}
	if action, content := ElicitationResult(&yes, empty, json.RawMessage(`{"answers":{"confirm":{"selected":["yes"]}}}`)); action != "accept" || content == nil {
		t.Fatalf("yes: %s %v", action, content)
	}
	if action, _ := ElicitationResult(&yes, empty, json.RawMessage(`{"answers":{"confirm":{"selected":["no"]}}}`)); action != "decline" {
		t.Fatalf("no: %s", action)
	}
	if _, ok := FromElicitation("lab", "x", json.RawMessage(`[1]`), nil); ok {
		t.Fatal("an unreadable form was taken")
	}
}

// A converted form is not held to the limits of a call: every field and
// every choice can be answered, the way the server requires.
func TestAConvertedFormKeepsEveryFieldAndChoice(t *testing.T) {
	var fields, enum []string
	for i := range MaxQuestions + 5 {
		fields = append(fields, fmt.Sprintf(`"f%02d":{"type":"string"}`, i))
	}
	for i := range MaxOptions + 3 {
		enum = append(enum, fmt.Sprintf(`"v%d"`, i))
	}
	fields = append(fields, `"pick":{"type":"string","enum":[`+strings.Join(enum, ",")+`]}`)
	schema := json.RawMessage(`{"type":"object","properties":{` + strings.Join(fields, ",") + `},"required":["pick"]}`)
	p, ok := FromElicitation("lab", "Many", schema, nil)
	if !ok || len(p.Questions) != MaxQuestions+6 {
		t.Fatalf("%d questions", len(p.Questions))
	}
	pick := p.Questions[len(p.Questions)-1]
	if pick.ID != "pick" || len(pick.Options) != MaxOptions+3 {
		t.Fatalf("pick %+v", pick)
	}
	last := fmt.Sprintf("v%d", MaxOptions+2)
	_, content := ElicitationResult(&p, schema, json.RawMessage(`{"answers":{"pick":{"selected":["`+last+`"]}}}`))
	if content["pick"] != last {
		t.Fatalf("content %v", content)
	}
}

// What a form has no field for says more than the form can carry: the
// answer then has to reach the agent as a message as well. ask_user's own
// payloads, and the other mechanisms, carry everything.
func TestSaysMoreIsWhatAFormCannotCarry(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","properties":{
	  "colour":{"type":"string","enum":["red","green"]},"notes":{"type":"string"}}}`)
	p, _ := FromElicitation("lab", "Pick", schema, nil)
	form := p.JSON()
	for answer, want := range map[string]bool{
		`{"answers":{"colour":{"selected":["red"]},"notes":{"other":"fine"}}}`: false,
		`{"answers":{"colour":{"selected":["red"]}},"general_note":"hurry"}`:   true,
		`{"answers":{"colour":{"selected":["red"],"note":"dark"}}}`:            true,
		`{"answers":{},"follow_up":"why red?"}`:                                true,
		`{"answers":{"colour":{"other":"purple"}}}`:                            true,
		`"just do it"`: true,
	} {
		if got := SaysMore(form, json.RawMessage(answer)); got != want {
			t.Errorf("%s: %v", answer, got)
		}
	}
	own := mustParse(t, `{"questions":[{"id":"db","question":"Which?","options":["pg"]}]}`)
	if SaysMore(own.JSON(), json.RawMessage(`{"answers":{"db":{"selected":["pg"],"note":"16"}},"general_note":"x"}`)) {
		t.Fatal("ask_user's own answer said more than it carries")
	}
}

func TestOpenCodeQuestionRoundTrip(t *testing.T) {
	p, ok := FromOpenCode(json.RawMessage(`[
	  {"question":"What is your favourite colour?","header":"Colour","options":[{"label":"Green","description":"g"},{"label":"Blue"}],"multiple":false},
	  {"question":"Which fruits do you like?","header":"Fruits","options":[{"label":"Apple"},{"label":"Pear"}],"multiple":true,"custom":false}]`))
	if !ok || p.Questions[0].Kind != KindSingle || p.Questions[1].Kind != KindMulti || p.Questions[1].AllowOther ||
		!p.Questions[0].AllowOther {
		t.Fatalf("payload %+v", p)
	}
	got := OpenCodeAnswers(&p, json.RawMessage(`{"answers":{"q1":{"selected":["Green"]},"q2":{"selected":["Apple"],"other":"mango"}},"follow_up":"Why?"}`))
	b, _ := json.Marshal(got)
	if string(b) != `[["Green"],["Apple","mango","The person asks back: Why?"]]` {
		t.Fatalf("answers %s", b)
	}
}

// handle sends one message to m and decodes the response.
func handle(t *testing.T, m *MCP, ctx context.Context, msg string) map[string]any {
	t.Helper()
	raw := m.Handle(ctx, json.RawMessage(msg))
	if raw == nil {
		return nil
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("response %s: %v", raw, err)
	}
	return out
}

// The MCP server answers the handshake, lists ask_user, and a call blocks
// until the person answers; the model then gets §5.2 as text.
func TestMCPPutsAndReturnsAtOnce(t *testing.T) {
	asked := make(chan Call, 1)
	m := &MCP{Version: "test", Instructions: Guidance("socrates_ask_user", "socrates_"),
		Put: func(ctx context.Context, c Call) (string, error) {
			asked <- c
			return "ask_1a2b3c4d", nil
		}}
	init := handle(t, m, context.Background(), `{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{}}}`)
	res := init["result"].(map[string]any)
	if res["protocolVersion"] != "2025-06-18" || !strings.Contains(res["instructions"].(string), "socrates_ask_user") ||
		!strings.Contains(res["instructions"].(string), "socrates_withdraw_question") {
		t.Fatalf("initialize %v", init)
	}
	if handle(t, m, context.Background(), `{"jsonrpc":"2.0","method":"notifications/initialized"}`) != nil {
		t.Fatal("a notification was answered")
	}
	list := handle(t, m, context.Background(), `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	tools := list["result"].(map[string]any)["tools"].([]any)
	if len(tools) != 1 || tools[0].(map[string]any)["name"] != Name {
		t.Fatalf("tools/list without questions %v", list)
	}
	r := handle(t, m, context.Background(), `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"ask_user",`+
		`"arguments":{"question":"Go?","kind":"confirm","blocks":"The deploy"},"_meta":{"claudecode/toolUseId":"toolu_1"}}}`)
	c := <-asked
	if c.ToolUseID != "toolu_1" || c.Payload.Questions[0].Question != "Go?" || c.Payload.Blocks != "The deploy" {
		t.Fatalf("call %+v", c)
	}
	result := r["result"].(map[string]any)
	text := result["content"].([]any)[0].(map[string]any)["text"].(string)
	if result["isError"] != false || !strings.Contains(text, "Question ask_1a2b3c4d is now with the person") ||
		!strings.Contains(text, "waiting for it: The deploy") {
		t.Fatalf("result %v", r)
	}
	// A bad call is the model's to fix: a tool error, nothing asked.
	bad := handle(t, m, context.Background(), `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"ask_user","arguments":{}}}`)
	if res := bad["result"].(map[string]any); res["isError"] != true || len(asked) != 0 {
		t.Fatalf("bad call %v", bad)
	}
	if unknown := handle(t, m, context.Background(), `{"jsonrpc":"2.0","id":4,"method":"resources/list"}`); unknown["error"] == nil {
		t.Fatalf("unknown method %v", unknown)
	}
	// A subagent's call asks nothing and tells it why.
	m.Put = func(context.Context, Call) (string, error) { return "", ErrSubagent }
	sub := handle(t, m, context.Background(), `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"ask_user",`+
		`"arguments":{"question":"Go?","blocks":"x"}}}`)
	if res := sub["result"].(map[string]any); res["isError"] != true ||
		!strings.Contains(res["content"].([]any)[0].(map[string]any)["text"].(string), "only the main agent") {
		t.Fatalf("subagent call %v", sub)
	}
}

// fakeQuestions is a chat's questions for check_questions and
// withdraw_question.
type fakeQuestions struct {
	list      []Asked
	withdrawn map[string]string
}

func (f *fakeQuestions) List(context.Context) ([]Asked, error) { return f.list, nil }

func (f *fakeQuestions) Withdraw(_ context.Context, id, reason string) (bool, error) {
	for i := range f.list {
		if f.list[i].ID == id && f.list[i].State == StateOpen {
			f.list[i].State, f.list[i].Reason = StateWithdrawn, reason
			f.withdrawn[id] = reason
			return true, nil
		}
	}
	return false, nil
}

// check_questions lists the questions with their state and answers and says
// not to poll; withdraw_question takes an open one back and refuses the rest.
func TestMCPChecksAndWithdrawsQuestions(t *testing.T) {
	one := func(q, blocks string) json.RawMessage {
		return mustParse(t, `{"question":"`+q+`","blocks":"`+blocks+`","options":[{"id":"pg","label":"PostgreSQL"}]}`).JSON()
	}
	f := &fakeQuestions{withdrawn: map[string]string{}, list: []Asked{
		{ID: "ask_00000001", Payload: one("Which database?", "The migration"), State: StateAnswered,
			Answer: json.RawMessage(`{"answers":{"q1":{"selected":["pg"]}}}`)},
		{ID: "ask_00000002", Payload: one("Deploy now?", "The release"), State: StateOpen},
	}}
	m := &MCP{Questions: f}
	list := handle(t, m, context.Background(), `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	var names []string
	for _, tool := range list["result"].(map[string]any)["tools"].([]any) {
		names = append(names, tool.(map[string]any)["name"].(string))
	}
	if strings.Join(names, ",") != "ask_user,check_questions,withdraw_question" {
		t.Fatalf("tools %v", names)
	}
	call := func(id int, name, args string) (string, bool) {
		r := handle(t, m, context.Background(), fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, id, name, args))
		res := r["result"].(map[string]any)
		return res["content"].([]any)[0].(map[string]any)["text"].(string), res["isError"] == true
	}
	text, failed := call(2, CheckName, `{}`)
	for _, want := range []string{"- ask_00000001 [answered] Which database?", "Answer: PostgreSQL [pg]",
		"- ask_00000002 [open] Deploy now?", "Waiting for it: The release", "1 open.", "do not call check_questions again"} {
		if failed || !strings.Contains(text, want) {
			t.Errorf("check_questions does not say %q:\n%s", want, text)
		}
	}
	if text, failed := call(3, WithdrawName, `{"question_id":"ask_00000002","reason":"Found it"}`); failed ||
		!strings.Contains(text, "is withdrawn") || f.withdrawn["ask_00000002"] != "Found it" {
		t.Fatalf("withdraw: %s %v", text, f.withdrawn)
	}
	if text, failed := call(4, WithdrawName, `{"question_id":"ask_00000001","reason":"x"}`); !failed || !strings.Contains(text, "not an open question") {
		t.Fatalf("withdraw of an answered one: %s", text)
	}
	if text, failed := call(5, WithdrawName, `{"reason":"x"}`); !failed || !strings.Contains(text, "question_id is missing") {
		t.Fatalf("withdraw without an id: %s", text)
	}
	if text, _ := call(6, CheckName, `{}`); strings.Contains(text, "open.") || !strings.Contains(text, "Withdrawn because: Found it") {
		t.Fatalf("check after the withdraw:\n%s", text)
	}
}

// ask_user's result names the asker's other open questions, and OpenNote
// the open ones but the one answered; with none open they say nothing.
func TestTheOpenQuestionsAreNamedToBeWithdrawn(t *testing.T) {
	one := func(q string) json.RawMessage { return mustParse(t, `{"question":"`+q+`","blocks":"x"}`).JSON() }
	f := &fakeQuestions{withdrawn: map[string]string{}, list: []Asked{
		{ID: "ask_00000001", Payload: one("Which database?"), State: StateAnswered},
		{ID: "ask_00000002", Payload: one("Deploy now?"), State: StateOpen},
		{ID: "ask_00000003", Payload: one("Which port?"), State: StateOpen},
	}}
	text := Queued(context.Background(), f, "ask_00000003", nil)
	if !strings.Contains(text, "Question ask_00000003 is now with the person") || !strings.Contains(text, "- ask_00000002: Deploy now?") ||
		strings.Contains(text, "- ask_00000003") || strings.Contains(text, "ask_00000001") || !strings.Contains(text, WithdrawName) {
		t.Fatalf("queued:\n%s", text)
	}
	if text := Queued(context.Background(), nil, "ask_00000003", nil); strings.Contains(text, "other open") {
		t.Fatalf("queued without questions:\n%s", text)
	}
	note := OpenNote(f.list, "ask_00000002", "this answer")
	if !strings.Contains(note, "- ask_00000003: Which port?") || strings.Contains(note, "ask_00000002") ||
		!strings.Contains(note, "only when this answer settles it") || !strings.Contains(note, WithdrawName) {
		t.Fatalf("note:\n%s", note)
	}
	if note := OpenNote(f.list[:2], "ask_00000002", "this answer"); note != "" {
		t.Fatalf("a note with nothing else open: %q", note)
	}
}

// A question that is open already, word for word, is not asked again: the
// call says which one asks it, and nothing goes to the person.
func TestTheSameQuestionIsAskedOnce(t *testing.T) {
	f := &fakeQuestions{withdrawn: map[string]string{}, list: []Asked{
		{ID: "ask_00000001", Payload: mustParse(t, `{"question":"Which cloud provider do we use?","blocks":"x"}`).JSON(), State: StateOpen},
		{ID: "ask_00000002", Payload: mustParse(t, `{"question":"Which port?","blocks":"x"}`).JSON(), State: StateWithdrawn},
	}}
	put := 0
	m := &MCP{Questions: f, Put: func(context.Context, Call) (string, error) { put++; return "ask_00000003", nil }}
	call := func(q string) string {
		r := handle(t, m, context.Background(), `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"ask_user","arguments":{"question":"`+q+`","blocks":"x"}}}`)
		return r["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	}
	if text := call("which cloud provider do we  use"); put != 0 || !strings.Contains(text, "question ask_00000001 asks this already") {
		t.Fatalf("asked again (%d): %s", put, text)
	}
	if text := call("Which port?"); put != 1 || !strings.Contains(text, "ask_00000003 is now with the person") ||
		!strings.Contains(text, "- ask_00000001: Which cloud provider do we use?") {
		t.Fatalf("a withdrawn question is asked anew (%d): %s", put, text)
	}
}

// A call whose context the carrier ends answers nothing; the carrier reads a
// call's id and a cancel's in order.
func TestMCPCancel(t *testing.T) {
	m := &MCP{
		Put: func(ctx context.Context, c Call) (string, error) {
			<-ctx.Done()
			return "", ctx.Err()
		},
	}
	call := json.RawMessage(`{"jsonrpc":"2.0","id":"c7","method":"tools/call",` +
		`"params":{"name":"ask_user","arguments":{"question":"Q","blocks":"x"}}}`)
	if id, ok := RequestID(call); !ok || id != `"c7"` {
		t.Fatalf("request id %q %v", id, ok)
	}
	cancelled := json.RawMessage(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId": "c7","reason":"aborted"}}`)
	if id, ok := Cancelled(cancelled); !ok || id != `"c7"` {
		t.Fatalf("cancelled id %q %v", id, ok)
	}
	if _, ok := RequestID(cancelled); ok {
		t.Fatal("a notification taken for a request")
	}
	if _, ok := Cancelled(call); ok {
		t.Fatal("a call taken for a cancel")
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan json.RawMessage, 1)
	go func() { done <- m.Handle(ctx, call) }()
	if m.Handle(context.Background(), cancelled) != nil {
		t.Fatal("the cancel was answered")
	}
	cancel()
	select {
	case r := <-done:
		if r != nil {
			t.Fatalf("a cancelled call answered %s", r)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the cancel did not end the call")
	}
}

// The MCP server lists the chat tools beside ask_user only when it has an
// endpoint for them, and hands a call of one to it.
func TestTheServerOffersTheChatTools(t *testing.T) {
	names := func(m *MCP) []string {
		raw := m.Handle(context.Background(), json.RawMessage(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
		var out struct {
			Result struct {
				Tools []struct {
					Name string `json:"name"`
				} `json:"tools"`
			} `json:"result"`
		}
		_ = json.Unmarshal(raw, &out)
		var list []string
		for _, tool := range out.Result.Tools {
			list = append(list, tool.Name)
		}
		return list
	}
	if got := strings.Join(names(&MCP{}), ","); got != "ask_user" {
		t.Fatalf("without an endpoint: %s", got)
	}
	m := &MCP{Chats: chattools.Endpoint{Socket: filepath.Join(t.TempDir(), "none.sock"), Token: "c.x"}}
	if got := strings.Join(names(m), ","); got != "ask_user,list_chats,read_chat,send_to_chat" {
		t.Fatalf("with one: %s", got)
	}
	raw := m.Handle(context.Background(), json.RawMessage(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"list_chats","arguments":{}}}`))
	if !strings.Contains(string(raw), `"isError":true`) || !strings.Contains(string(raw), "could not be reached") {
		t.Fatalf("a call to a server that is not there: %s", raw)
	}
	raw = (&MCP{}).Handle(context.Background(), json.RawMessage(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"list_chats","arguments":{}}}`))
	if !strings.Contains(string(raw), "has no tool list_chats") {
		t.Fatalf("a chat tool without an endpoint: %s", raw)
	}
}

// A request_mcp_server question's answer says whether its server was
// switched on; only the option "on" is a yes.
func TestAnMCPRequestsAnswerSaysWhatBecameOfTheServer(t *testing.T) {
	p := &Payload{MCP: "db", Questions: []Question{{ID: "q1", Header: "MCP server", Question: "May the agent switch on db?",
		Kind: KindSingle, Options: []Option{{ID: MCPOn, Label: "Switch it on"}, {ID: MCPOff, Label: "Keep it off"}}}}}
	yes := json.RawMessage(`{"answers":{"q1":{"selected":["on"]}}}`)
	no := json.RawMessage(`{"answers":{"q1":{"selected":["off"]}}}`)
	skipped := json.RawMessage(`{"answers":{"q1":{"skipped":true}}}`)
	if !MCPApproved(p, yes) || MCPApproved(p, no) || MCPApproved(p, skipped) || MCPApproved(&Payload{Questions: p.Questions}, yes) {
		t.Fatal("MCPApproved")
	}
	if text := MessageText("ask_1", p.JSON(), yes); !strings.Contains(text, "Socrates switched the MCP server `db` on for this chat") {
		t.Fatalf("the yes: %s", text)
	}
	if text := MessageText("ask_1", p.JSON(), skipped); !strings.Contains(text, "The MCP server `db` stays off") {
		t.Fatalf("a skipped one: %s", text)
	}
	if text := MessageText("ask_1", (&Payload{Questions: p.Questions}).JSON(), yes); strings.Contains(text, "MCP server `db`") {
		t.Fatalf("an ask_user question: %s", text)
	}
}
