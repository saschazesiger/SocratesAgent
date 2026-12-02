package harnesses

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
)

// antigravityHomeEnv is the account's folder in an account's environment
// (antigravity.HomeEnv, which this package cannot import): agy's own
// commands run with it as HOME, so that they read that account's login.
const antigravityHomeEnv = "SOCRATES_ANTIGRAVITY_HOME"

// antigravityModels asks `agy models` what it can run: once as each account
// in envs (a Google account's plan decides its models), else in the
// service's own environment. The lists are merged, the first account's
// order first.
func antigravityModels(ctx context.Context, bin string, envs [][]string) (Catalog, error) {
	if bin == "" {
		bin = "agy"
	}
	if len(envs) == 0 {
		envs = [][]string{nil}
	}
	var merged Catalog
	seen := map[string]bool{}
	var errs []error
	for _, env := range envs {
		cat, err := antigravityModelsOnce(ctx, bin, env)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for _, m := range cat.Models {
			if seen[m.ID] {
				continue
			}
			seen[m.ID] = true
			m.Default = len(merged.Models) == 0
			merged.Models = append(merged.Models, m)
		}
	}
	if len(merged.Models) == 0 {
		if len(errs) > 0 {
			return Catalog{}, errors.Join(errs...)
		}
		return Catalog{}, errors.New("agy listed no models")
	}
	return merged, nil
}

func antigravityModelsOnce(ctx context.Context, bin string, env []string) (Catalog, error) {
	ctx, cancel := context.WithTimeout(ctx, modelsTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "models")
	if env == nil {
		// No account yet: the server's own environment, still with agy's
		// updater off (Socrates' updater moves the binary).
		env = os.Environ()
	}
	cmd.Env = antigravityCommandEnv(env)
	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && len(exit.Stderr) > 0 {
			return Catalog{}, fmt.Errorf("agy would not list its models: %s", strings.TrimSpace(string(exit.Stderr)))
		}
		return Catalog{}, fmt.Errorf("agy would not list its models: %w", err)
	}
	return parseAntigravityModels(string(out))
}

// antigravityCommandEnv is the environment one of agy's own commands runs
// in for an account: the account's, with its folder as HOME, the login read
// from agy's own file, and no update started by a listing.
func antigravityCommandEnv(env []string) []string {
	home, own := "", ""
	var out []string
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		switch {
		case k == antigravityHomeEnv:
			home = v
		case k == "HOME":
			own = v
		case k == "DBUS_SESSION_BUS_ADDRESS", strings.HasPrefix(k, "AGY_"), strings.HasPrefix(k, "SOCRATES_"):
		default:
			out = append(out, kv)
		}
	}
	if home == "" {
		home = own
	}
	if home != "" {
		out = append(out, "HOME="+home)
	}
	return append(out, "AGY_CLI_DISABLE_AUTO_UPDATE=true", "AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1")
}

// antigravityEffortSuffix is the effort agy puts at the end of a model's
// slug (gemini-4-neon-high).
var antigravityEffortSuffix = regexp.MustCompile(`-(minimal|low|medium|high|xhigh|max)$`)

// parseAntigravityModels reads `agy models`: one model a line, its slug
// first and its label after it. The models whose slugs differ only in their
// effort suffix are one model of the picker, with those efforts.
func parseAntigravityModels(out string) (Catalog, error) {
	var cat Catalog
	index := map[string]int{}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		slug := strings.Trim(fields[0], "•*-:")
		if !strings.Contains(slug, "-") || strings.ToLower(slug) != slug {
			// A heading or a note, not a model.
			continue
		}
		label := strings.TrimSpace(strings.TrimPrefix(line, fields[0]))
		label = strings.Trim(label, " -–—:()")
		base, effort := slug, ""
		if m := antigravityEffortSuffix.FindStringSubmatch(slug); m != nil {
			base, effort = strings.TrimSuffix(slug, m[0]), m[1]
		}
		if label == "" {
			label = base
		} else if effort != "" {
			label = strings.TrimSpace(regexp.MustCompile(`(?i)\s*[(\[]?\b`+effort+`\b[)\]]?\s*$`).ReplaceAllString(label, ""))
		}
		if i, ok := index[base]; ok {
			if effort != "" {
				cat.Models[i].Efforts = OrderEfforts(append(cat.Models[i].Efforts, effort))
			}
			continue
		}
		m := Model{ID: base, Label: label}
		if effort != "" {
			m.Efforts = []string{effort}
		}
		index[base] = len(cat.Models)
		cat.Models = append(cat.Models, m)
	}
	if len(cat.Models) == 0 {
		return Catalog{}, errors.New("agy listed no models")
	}
	cat.Models[0].Default = true
	return cat, nil
}
