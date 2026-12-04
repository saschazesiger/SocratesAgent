// Command fakeagy stands in for Google's Antigravity CLI (agy) in the tests
// and the browser suite: `agy acp` as an Agent Client Protocol server on
// stdio whose "model" plays a script chosen by the prompt's first word, `agy
// acp --login` as the terminal sign-in, and `agy models`, `agy usage` and
// `agy --version`. Its conversations live under the --gemini-dir it is
// given, as agy keeps them (antigravity-cli/conversations), so that a resume,
// a load and an account switch find them.
package main

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const version = "1.5.22-fake"

func main() {
	args := os.Args[1:]
	if len(args) > 0 && (args[0] == "--version" || args[0] == "-v") {
		fmt.Println(version)
		return
	}
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "fakeagy: the interactive CLI is not faked")
		os.Exit(2)
	}
	switch args[0] {
	case "models":
		if !signedIn(filepath.Join(home(), ".gemini")) {
			fmt.Fprintln(os.Stderr, "Error: not logged in. Run agy to log in.")
			os.Exit(1)
		}
		fmt.Print(modelsText)
	case "usage":
		if !signedIn(filepath.Join(home(), ".gemini")) {
			fmt.Fprintln(os.Stderr, "Error: not logged in. Run agy to log in.")
			os.Exit(1)
		}
		if _, err := os.Stat(verifyFile()); err == nil {
			fmt.Fprint(os.Stderr, verifyText)
			os.Exit(1)
		}
		fmt.Println(usageJSON(time.Now()))
	case "acp":
		geminiDir, login := filepath.Join(home(), ".gemini"), false
		for i := 1; i < len(args); i++ {
			switch args[i] {
			case "--gemini-dir", "--gemini_dir":
				if i+1 < len(args) {
					geminiDir = args[i+1]
					i++
				}
			case "--login":
				login = true
			}
		}
		if login {
			os.Exit(signIn(geminiDir))
		}
		serve(geminiDir)
	default:
		fmt.Fprintf(os.Stderr, "fakeagy: %s is not faked\n", args[0])
		os.Exit(2)
	}
}

func home() string { return os.Getenv("HOME") }

// verifyFile, when it exists in the account's folder, has the fake play an
// account Google wants verified first: `agy usage` fails as agy 1.5.x does.
func verifyFile() string { return filepath.Join(home(), ".gemini", "fake-verify") }

// verifyText is what agy 1.5.x prints to stderr then.
const verifyText = `Error: Eligibility check failed: Your current account is not eligible for Antigravity. Verify your account to continue.

Alternatively, try signing in with another personal Google account.

Please verify your account in your browser to continue:
https://accounts.google.com/v3/signin/continue?plt=FAKE-verify&continue=https://developers.google.com/gemini-code-assist/auth/auth_success_gemini&sarp=1&scc=1&flowName=GlifWebSignIn&authuser
`

// loginFile is where the fake keeps a login, as agy does with file storage.
func loginFile(geminiDir string) string {
	return filepath.Join(geminiDir, "antigravity-cli", "antigravity-oauth-token")
}

func signedIn(geminiDir string) bool {
	fi, err := os.Stat(loginFile(geminiDir))
	return err == nil && fi.Size() > 0
}

// signIn is `agy acp --login`: the page to open, then the code it shows; a
// code of "bad" is refused and asked for again, any other is a login.
func signIn(geminiDir string) int {
	fmt.Println("Open this link in a browser to log in with Google:")
	fmt.Println("  https://accounts.google.com/o/oauth2/auth?client_id=fake&redirect_uri=https%3A%2F%2Fantigravity.google%2Foauth-callback&state=" + newID()[:8])
	in := bufio.NewReader(os.Stdin)
	for {
		fmt.Print("Then paste the authorization code, or the full URL of the page you land on, and press Enter: ")
		line, err := in.ReadString('\n')
		if err != nil {
			return 1
		}
		code := strings.TrimSpace(line)
		if code == "" || code == "bad" {
			fmt.Println("Invalid authorization code. Try again.")
			continue
		}
		if code == "refuse" {
			fmt.Println("Login failed: the authorization code was rejected")
			return 1
		}
		if err := os.MkdirAll(filepath.Dir(loginFile(geminiDir)), 0o700); err != nil {
			fmt.Println(err)
			return 1
		}
		if err := os.WriteFile(loginFile(geminiDir), []byte(`{"fake":true}`), 0o600); err != nil {
			fmt.Println(err)
			return 1
		}
		fmt.Println("Logged in as fake@example.com.")
		return 0
	}
}

func newID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	h := hex.EncodeToString(b)
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// modelsText is what `agy models` prints.
const modelsText = `gemini-4-neon-high    Gemini 4 Neon (High)
gemini-4-neon-medium  Gemini 4 Neon (Medium)
gemini-4-neon-low     Gemini 4 Neon (Low)
gemini-4-hydrogen-high  Gemini 4 Hydrogen (High)
gemini-4-hydrogen-low   Gemini 4 Hydrogen (Low)
`

// usageJSON is what `agy usage --json` prints, in agy 1.5.22's shape: per
// group of models a weekly and a five-hour bucket with the fraction left; a
// bucket never touched renews "1970".
func usageJSON(now time.Time) string {
	week := now.Add(5*24*time.Hour + 3*time.Hour).UTC().Format(time.RFC3339)
	five := now.Add(4*time.Hour + 10*time.Minute).UTC().Format(time.RFC3339)
	return `{"conversation_id":"","status":"SUCCESS","response":"","command":{"name":"usage","data":{"groups":[` +
		`{"name":"Gemini Models","buckets":[{"id":"gemini-weekly","name":"Weekly Limit Remaining","window":"weekly","remaining_fraction":0.7,"reset_time":"` + week + `"},` +
		`{"id":"gemini-5h","name":"Five Hour Limit Remaining","window":"5h","remaining_fraction":0.88,"reset_time":"` + five + `"}]},` +
		`{"name":"Claude and GPT models","buckets":[{"id":"3p-weekly","name":"Weekly Limit Remaining","window":"weekly","remaining_fraction":1,"reset_time":"1970-01-01T00:00:00Z"},` +
		`{"id":"3p-5h","name":"Five Hour Limit Remaining","window":"5h","remaining_fraction":1,"reset_time":"1970-01-01T00:00:00Z"}]}]}}}`
}

func writeJSON(path string, v any) error {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
