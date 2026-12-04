package accounts

import (
	"context"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/saschazesiger/SocratesAgent/internal/agent/antigravity"
	"github.com/saschazesiger/SocratesAgent/internal/store"
)

func agyAccount(t *testing.T) (string, *store.Account, []string) {
	t.Helper()
	data := t.TempDir()
	a := &store.Account{ID: NewID(), Agent: Antigravity, Kind: Subscription}
	if err := Prepare(data, a); err != nil {
		t.Fatal(err)
	}
	return data, a, Env(data, a, os.Environ())
}

// agy's sign-in shows Google's page, asks again for a code that is not one,
// and ends signed in when one is taken: the login is agy's own, in the
// account's folder, and the address it says it signed in is handed on.
func TestAnAntigravitySignInTakesThePastedCode(t *testing.T) {
	data, a, env := agyAccount(t)
	if Detect(data, a).SignedIn {
		t.Fatal("signed in before the sign-in")
	}
	ended, said := make(chan error, 1), make(chan string, 1)
	s := NewSignIns()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	flow, err := s.StartAntigravity(ctx, a.ID, fakeAgy, env, func(err error) { ended <- err }, func(email string) { said <- email })
	if err != nil {
		t.Fatal(err)
	}
	defer s.Cancel(a.ID)
	if flow.State != FlowCode || !strings.HasPrefix(flow.URL, "https://accounts.google.com/o/oauth2/auth?") || flow.Agent != Antigravity {
		t.Fatalf("the flow: %+v", flow)
	}
	if _, err := s.Code(ctx, a.ID, "bad"); err == nil || !strings.Contains(err.Error(), "Invalid") {
		t.Fatalf("a code that is not one: %v", err)
	}
	flow, err = s.Code(ctx, a.ID, "4/0Afake-code")
	if err != nil || flow.State != FlowDone {
		t.Fatalf("the good code: %+v %v", flow, err)
	}
	if err := <-ended; err != nil {
		t.Fatalf("onDone: %v", err)
	}
	select {
	case email := <-said:
		if email != "fake@example.com" {
			t.Fatalf("the address: %q", email)
		}
	default:
		t.Fatal("no address")
	}
	if !Detect(data, a).SignedIn {
		t.Fatal("not signed in after the sign-in")
	}
	windows, err := ReadAntigravityUsage(ctx, fakeAgy, env)
	if err != nil || len(windows) != 4 || windows[0].Label != "7d" || windows[1].Label != "5h" ||
		windows[2].Label != "Claude and GPT 7d" || windows[1].ResetsAt == 0 || windows[2].ResetsAt != 0 {
		t.Fatalf("usage %+v %v", windows, err)
	}
	if u := windows[1].UsedPercent; u < 11.9 || u > 12.1 {
		t.Fatalf("5h used %v", u)
	}
	// Google wanting the account verified first: the page agy names.
	if err := os.WriteFile(filepath.Join(antigravity.GeminiDir(Folder(data, a.Agent, a.ID)), "fake-verify"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = ReadAntigravityUsage(ctx, fakeAgy, env)
	var asked *VerifyError
	if !errors.As(err, &asked) || !strings.HasPrefix(asked.URL, "https://accounts.google.com/v3/signin/continue?plt=FAKE-verify&") {
		t.Fatalf("an account to verify: %v", err)
	}
}

// A code Google refuses ends the sign-in with agy's own words.
func TestAnAntigravitySignInRefusedSaysWhy(t *testing.T) {
	_, a, env := agyAccount(t)
	ended := make(chan error, 1)
	s := NewSignIns()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if _, err := s.StartAntigravity(ctx, a.ID, fakeAgy, env, func(err error) { ended <- err }, func(string) { t.Error("an address for a refused sign-in") }); err != nil {
		t.Fatal(err)
	}
	defer s.Cancel(a.ID)
	_, _ = s.Code(ctx, a.ID, "refuse")
	if err := <-ended; err == nil || !strings.Contains(err.Error(), "rejected") {
		t.Fatalf("onDone: %v", err)
	}
	if _, err := ReadAntigravityUsage(ctx, fakeAgy, env); err == nil || !strings.Contains(err.Error(), "not logged in") {
		t.Fatalf("the usage of an account not signed in: %v", err)
	}
}

// agy 1.5.22's own usage reading, as it printed it.
func TestAntigravityUsageIsRead(t *testing.T) {
	out := `{"conversation_id":"","status":"SUCCESS","response":"Gemini Models\tWeekly Limit Remaining\t99%\t2026-12-09T09:59:15Z\n","duration_seconds":0,"num_turns":0,"usage":{"input_tokens":0},"command":{"name":"usage","data":{"description":"Within each group...","groups":[{"name":"Gemini Models","description":"Models within this group: Gemini 4 Neon","buckets":[{"id":"gemini-weekly","name":"Weekly Limit Remaining","description":"...","window":"weekly","remaining_fraction":0.9884657859802246,"reset_time":"2026-12-09T09:59:15Z"},{"id":"gemini-5h","name":"Five Hour Limit Remaining","window":"5h","remaining_fraction":0.9838631749153137,"reset_time":"2026-12-02T14:59:15Z"}]},{"name":"Claude and GPT models","buckets":[{"id":"3p-weekly","name":"Weekly Limit Remaining","window":"weekly","remaining_fraction":1,"reset_time":"1970-01-01T00:00:00Z"},{"id":"3p-5h","name":"Five Hour Limit Remaining","window":"5h","remaining_fraction":0,"reset_time":"2026-12-02T12:00:00Z"}]}]}}}`
	w, err := parseAntigravityUsage([]byte(out))
	if err != nil || len(w) != 4 {
		t.Fatalf("%+v %v", w, err)
	}
	if w[0].Label != "7d" || w[0].UsedPercent < 1.1 || w[0].UsedPercent > 1.2 || w[0].ResetsAt != 1796810355 {
		t.Fatalf("weekly %+v", w[0])
	}
	if w[2].Label != "Claude and GPT 7d" || w[2].UsedPercent != 0 || w[2].ResetsAt != 0 {
		t.Fatalf("an untouched window %+v", w[2])
	}
	if w[3].Label != "Claude and GPT 5h" || w[3].UsedPercent != 100 {
		t.Fatalf("a window used up %+v", w[3])
	}
	if _, err := parseAntigravityUsage([]byte("Fetching...")); err == nil {
		t.Fatal("no JSON read as a reading")
	}
}

func TestLoggedInAs(t *testing.T) {
	for out, want := range map[string]string{
		"Open this link...\r\nThen paste...: \r\nLogged in as someone@gmail.com.\r\n":                                            "someone@gmail.com",
		"\x1b[32mLogged in as a.b@example.org\x1b[0m\n":                                                                          "a.b@example.org",
		"Then paste the authorization code, or the full URL of the page you land on, and press Enter: Logged in as x@y.dev.\r\n": "x@y.dev",
		"Login failed: rejected\n": "",
	} {
		if got := loggedInAs(out); got != want {
			t.Errorf("%q: %q, want %q", out, got, want)
		}
	}
}

// TestLiveAntigravitySignInPage: the real agy's sign-in, read off the
// terminal as the card shows it - Google's whole page address, however the
// terminal wrapped it - then given up. SOCRATES_REAL_AGY=1; no Google login
// is made.
func TestLiveAntigravitySignInPage(t *testing.T) {
	if os.Getenv("SOCRATES_REAL_AGY") != "1" {
		t.Skip("SOCRATES_REAL_AGY=1 runs the real agy")
	}
	bin, err := exec.LookPath("agy")
	if err != nil {
		t.Skip("no agy")
	}
	data, a, env := agyAccount(t)
	s := NewSignIns()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	flow, err := s.StartAntigravity(ctx, a.ID, bin, env, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Cancel(a.ID)
	u, err := url.Parse(flow.URL)
	if err != nil || u.Host != "accounts.google.com" || flow.State != FlowCode {
		t.Fatalf("the flow %+v: %v", flow, err)
	}
	q := u.Query()
	for _, key := range []string{"client_id", "code_challenge", "redirect_uri", "scope", "state"} {
		if q.Get(key) == "" {
			t.Fatalf("the page address lacks %s: %s", key, flow.URL)
		}
	}
	if !strings.Contains(q.Get("scope"), "openid") || q.Get("redirect_uri") != "https://antigravity.google/oauth-callback" {
		t.Fatalf("the page address was cut: %s", flow.URL)
	}
	if Detect(data, a).SignedIn {
		t.Fatal("signed in without a code")
	}
}
