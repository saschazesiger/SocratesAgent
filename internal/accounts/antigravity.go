package accounts

import (
	"errors"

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
