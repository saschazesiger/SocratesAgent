package harnesses

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/saschazesiger/SocratesAgent/internal/config"
)

// The three ways a session decides where it works.
const (
	// WorkdirDynamic gives every session a fresh directory of its own under
	// the workspace root. It is the default because two agents in one
	// directory is how a morning gets lost.
	WorkdirDynamic = "dynamic"
	// WorkdirPreset is one of Admin's folders (settings.workspace.presets):
	// a fixed folder on the server that chats share, such as one an outside
	// tool keeps in sync (REPOS.md §4.6).
	WorkdirPreset = "preset"
	// WorkdirCustom is a path typed into the sheet, and it is only offered
	// when the dashboard allows it: on a machine published through a tunnel,
	// "anywhere on the disk" is a decision rather than a default.
	WorkdirCustom = "custom"
)

// WorkdirModes is every mode, in the order the sheet offers them.
var WorkdirModes = []string{WorkdirDynamic, WorkdirPreset, WorkdirCustom}

// blockedRoots are the directories a custom path may never resolve to. They
// are the ones where an agent with write access is not a mistake but an
// incident, and none of them is ever what somebody meant to type.
var blockedRoots = []string{"/", "/etc", "/usr", "/bin", "/sbin", "/boot"}

// blockedTrees are refused with everything under them. They are the kernel's
// own filesystems: a workspace cannot live there, and a path that reaches into
// one is either a mistake or an attempt.
var blockedTrees = []string{"/proc", "/sys", "/dev"}

// ResolveWorkdir turns a mode and a path from the new-session sheet into the
// directory a session actually runs in, creating it where the mode says to.
//
// Every rule here is enforced on the server. Hiding a control in the sheet is
// a presentation choice; this function is the boundary, and the HTTP layer
// answers 400 with whatever it says.
func ResolveWorkdir(settings config.Settings, mode, path, harness, id string) (string, error) {
	switch mode {
	case "", WorkdirDynamic:
		return dynamicWorkdir(settings, harness, id)
	case WorkdirPreset:
		return presetWorkdir(settings, path)
	case WorkdirCustom:
		return customWorkdir(settings, path)
	}
	return "", fmt.Errorf("%q is not a way of choosing a working directory", mode)
}

// dynamicWorkdir creates <root>/<harness>-<yyyymmdd-hhmmss>-<id[:8]>. The name
// is readable in a shell prompt and unique in a listing, which is the whole of
// what it is for.
func dynamicWorkdir(settings config.Settings, harness, id string) (string, error) {
	root, err := checkPath(settings.Workspace.Root)
	if err != nil {
		return "", err
	}
	if harness == "" {
		harness = "session"
	}
	short := id
	if len(short) > 8 {
		short = short[:8]
	}
	name := fmt.Sprintf("%s-%s-%s", harness, time.Now().Format("20060102-150405"), short)
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("the workspace directory could not be created: %w", err)
	}
	if err := insideRoot(root, dir); err != nil {
		return "", err
	}
	return dir, nil
}

// presetWorkdir accepts one of Admin's folders and nothing else. The path is
// not created: a folder that is not there is a mount that is down or a sync
// that has not run, and quietly making an empty directory would hide that.
func presetWorkdir(settings config.Settings, path string) (string, error) {
	clean, err := checkPath(path)
	if err != nil {
		return "", err
	}
	known := false
	for _, p := range settings.Workspace.Presets {
		if filepath.Clean(strings.TrimSpace(p.Path)) == clean {
			known = true
			break
		}
	}
	if !known {
		return "", fmt.Errorf("%s is not one of the folders in Admin → Folders", clean)
	}
	info, err := os.Stat(clean)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("the folder %s is not there on this server", clean)
	}
	return clean, nil
}

// CheckFolder is what a folder of Admin's has to be: an absolute path, and
// not one of the places an agent is never given (the root of the disk, /etc,
// the kernel's filesystems). It answers the cleaned path. Whether the folder
// is there is not asked: a mount that is down is saved with a warning.
func CheckFolder(path string) (string, error) {
	clean, err := checkPath(path)
	if err != nil {
		return "", err
	}
	for _, candidate := range []string{clean, resolveExisting(clean)} {
		if blockedPath(candidate) {
			return "", fmt.Errorf("%s is not a place to run an agent", clean)
		}
	}
	return clean, nil
}

// customWorkdir accepts a path the person typed. There is no containment rule
// - they asked for it explicitly - but the handful of directories that are
// never an answer are refused, and the sheet has to be allowed to ask at all.
func customWorkdir(settings config.Settings, path string) (string, error) {
	clean, err := checkCustom(settings, path)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(clean, 0o755); err != nil {
		return "", fmt.Errorf("the working directory could not be created: %w", err)
	}
	return clean, nil
}

// checkCustom is every rule a typed-in directory has to pass, without making
// it.
func checkCustom(settings config.Settings, path string) (string, error) {
	if !settings.Workspace.AllowCustom {
		return "", fmt.Errorf("this Socrates does not allow a typed-in working directory")
	}
	clean, err := checkPath(path)
	if err != nil {
		return "", err
	}
	// Both the path as written and the path it resolves to are judged.
	// Resolving matters because MkdirAll follows a symlink, so /tmp/somewhere
	// -> / would otherwise put an agent at the root of the disk under a
	// harmless-looking name. Judging the written form matters too, because on
	// a merged-usr machine /bin resolves to /usr/bin, and "/bin" is still not
	// somewhere anybody meant to work.
	for _, candidate := range []string{clean, resolveExisting(clean)} {
		if blockedPath(candidate) {
			return "", fmt.Errorf("%s is not a place to run an agent", clean)
		}
	}
	return clean, nil
}

// PointWorkdir is the folder a session is pointed to when its own is not on
// this machine - a restore brings the chats back, not the code they worked
// on (REBUILD §6.2). It answers the way of choosing it and the cleaned path:
// a preset when the path is one, otherwise a typed-in directory under the
// same rules as a new session's. Unlike a new session's, the folder must be
// there already: pointing a session at a folder that does not exist would
// only move what is missing.
func PointWorkdir(settings config.Settings, path string) (string, string, error) {
	clean, err := checkPath(path)
	if err != nil {
		return "", "", err
	}
	mode := WorkdirCustom
	for _, p := range settings.Workspace.Presets {
		if filepath.Clean(strings.TrimSpace(p.Path)) == clean {
			mode = WorkdirPreset
			break
		}
	}
	if mode == WorkdirCustom {
		if clean, err = checkCustom(settings, clean); err != nil {
			return "", "", err
		}
	}
	info, err := os.Stat(clean)
	if err != nil || !info.IsDir() {
		return "", "", fmt.Errorf("there is no folder %s on this machine", clean)
	}
	return mode, clean, nil
}

// CheckWorkdir is ResolveWorkdir for a prepared session: the same rules, and
// nothing made. A prepared session may wait for days, and a directory created
// for it now would be an empty directory in the workspace for every draft
// that is never started. It answers the path to store - the cleaned path for
// a preset or a custom directory, and "" for a dynamic one, whose name is
// only decided when the session starts. ResolveWorkdir runs again at the
// start and is the check that counts; this one is so that a mistake is
// pointed out while the person is still looking at the form.
func CheckWorkdir(settings config.Settings, mode, path string) (string, error) {
	switch mode {
	case "", WorkdirDynamic:
		if _, err := checkPath(settings.Workspace.Root); err != nil {
			return "", err
		}
		return "", nil
	case WorkdirPreset:
		return presetWorkdir(settings, path)
	case WorkdirCustom:
		return checkCustom(settings, path)
	}
	return "", fmt.Errorf("%q is not a way of choosing a working directory", mode)
}

// blockedPath reports whether a path is one of the places an agent may never
// be given, either exactly or - for the kernel's own filesystems, where
// nothing at all is a workspace - anywhere underneath. Each place is matched
// as written and as it resolves, because on some systems it is itself a
// link: macOS's /etc is /private/etc, so a link to /etc resolves to a name
// the list would not otherwise know.
func blockedPath(path string) bool {
	for _, blocked := range blockedRoots {
		if path == blocked || path == resolveExisting(blocked) {
			return true
		}
	}
	for _, tree := range blockedTrees {
		for _, t := range []string{tree, resolveExisting(tree)} {
			if path == t || strings.HasPrefix(path, t+string(os.PathSeparator)) {
				return true
			}
		}
	}
	return false
}

// resolveExisting follows the symlinks of the longest part of a path that
// exists, and puts the rest back on the end. A custom directory is usually
// asked for before it exists, so resolving the whole path would answer
// nothing; resolving the part that is there is what catches a link in it.
func resolveExisting(path string) string {
	rest := ""
	for current := path; ; {
		if resolved, err := filepath.EvalSymlinks(current); err == nil {
			return filepath.Join(resolved, rest)
		}
		parent := filepath.Dir(current)
		if parent == current {
			return path
		}
		rest = filepath.Join(filepath.Base(current), rest)
		current = parent
	}
}

// checkPath is the shape every path has to have: absolute, clean, and with no
// parent-directory element left in it after cleaning.
func checkPath(path string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", fmt.Errorf("a working directory is needed")
	}
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("the working directory %s is not an absolute path", path)
	}
	clean := filepath.Clean(path)
	for _, part := range strings.Split(clean, string(os.PathSeparator)) {
		if part == ".." {
			return "", fmt.Errorf("the working directory %s walks out of itself", path)
		}
	}
	return clean, nil
}

// insideRoot checks containment through the symlinks, so that a root which is
// itself a link, or a session directory that turned out to be one, is compared
// as the place it really is.
func insideRoot(root, dir string) error {
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		realRoot = root
	}
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		realDir = dir
	}
	if realDir == realRoot {
		return nil
	}
	if !strings.HasPrefix(realDir, realRoot+string(os.PathSeparator)) {
		return fmt.Errorf("%s is outside the workspace root %s", dir, root)
	}
	return nil
}
