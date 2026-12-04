package accounts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/saschazesiger/SocratesAgent/internal/agent/antigravity"
)

// The Antigravity CLI keeps an account's whole state under the --gemini-dir
// its chats are started with, <account>/.gemini (antigravity.GeminiDir); its
// own commands, which take no such flag, run with the account's folder as
// HOME (antigravity.CommandEnv). Its sign-in is its own `agy acp --login`:
// it prints Google's page, and the code that page shows is typed into it
// (StartAntigravity). The login file it writes is never read by Socrates:
// Google's terms keep an Antigravity login to the Antigravity runtime.

// antigravityLogin is the environment and argv of agy's sign-in for the
// account whose environment env is.
func antigravityLogin(env []string) ([]string, []string, error) {
	home := ""
	for i := len(env) - 1; i >= 0 && home == ""; i-- {
		if k, v, ok := cut(env[i]); ok && k == antigravity.HomeEnv {
			home = v
		}
	}
	if home == "" {
		return nil, nil, errors.New("the account's folder is not known")
	}
	return antigravity.ProcessEnv(env), antigravity.LoginArgs(home), nil
}

func cut(kv string) (string, string, bool) {
	for i := 0; i < len(kv); i++ {
		if kv[i] == '=' {
			return kv[:i], kv[i+1:], true
		}
	}
	return "", "", false
}

// loggedIn is what agy ends a sign-in with: "Logged in as <address>.", at
// the end of a line (which may start with its prompt, when the code was typed
// before agy asked for it).
var loggedIn = regexp.MustCompile(`(?m)Logged in as (\S+@\S+?)\.?\s*$`)

// loggedInAs is the address a sign-in's output says it signed in, "" when
// it says none.
func loggedInAs(out string) string {
	m := loggedIn.FindAllStringSubmatch(strings.ReplaceAll(plainText(out), "\r", ""), -1)
	if len(m) == 0 {
		return ""
	}
	return m[len(m)-1][1]
}

// ReadAntigravityUsage asks agy, as the account whose environment env is,
// how much of its limits is used (`agy usage --json`): per group of models
// a five-hour and a weekly window. Gemini's are the account's "5h" and "7d"
// (the models a chat runs on unless told otherwise), the other groups' are
// named after them ("Claude and GPT 5h"). A window never used - agy says it
// renews in 1970 - reads 0% with no renewal. An account Google wants
// verified first is a *VerifyError.
func ReadAntigravityUsage(ctx context.Context, bin string, env []string) ([]Window, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "usage", "--json")
	cmd.Env = antigravity.CommandEnv(env)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil {
		said := plainText(stderr.String() + "\n" + string(out))
		if antigravity.IsVerifyError(said) {
			return nil, &VerifyError{URL: antigravity.VerifyURL(said)}
		}
		if words := lastWords(stderr.String()); words != "" {
			return nil, fmt.Errorf("agy usage: %s", words)
		}
		return nil, fmt.Errorf("agy usage: %w", err)
	}
	return parseAntigravityUsage(out)
}

// VerifyError is `agy usage` saying that Google asks for the account to be
// verified at Google before Antigravity may use it (antigravity/verify.go).
// URL is the page agy named for it, "" when it named none.
type VerifyError struct{ URL string }

func (e *VerifyError) Error() string {
	return "agy usage: Google asks to verify the account at Google"
}

// parseAntigravityUsage reads `agy usage --json`.
func parseAntigravityUsage(out []byte) ([]Window, error) {
	var doc struct {
		Command struct {
			Data struct {
				Groups []struct {
					Name    string `json:"name"`
					Buckets []struct {
						Window    string   `json:"window"`
						Remaining *float64 `json:"remaining_fraction"`
						ResetTime string   `json:"reset_time"`
					} `json:"buckets"`
				} `json:"groups"`
			} `json:"data"`
		} `json:"command"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(out), &doc); err != nil {
		return nil, fmt.Errorf("agy usage: %w", err)
	}
	var windows []Window
	for _, g := range doc.Command.Data.Groups {
		prefix := ""
		if !strings.HasPrefix(strings.ToLower(g.Name), "gemini") {
			prefix = strings.TrimSpace(strings.TrimSuffix(strings.TrimSuffix(g.Name, " models"), " Models")) + " "
		}
		for _, b := range g.Buckets {
			if b.Remaining == nil {
				continue
			}
			label := WindowLabel(b.Window)
			if label != "5h" && label != "7d" {
				continue
			}
			w := Window{Label: prefix + label, UsedPercent: max(0, min(100, (1-*b.Remaining)*100))}
			if at, err := time.Parse(time.RFC3339, b.ResetTime); err == nil && at.Year() > 2000 {
				w.ResetsAt = at.Unix()
			}
			windows = append(windows, w)
		}
	}
	return windows, nil
}
