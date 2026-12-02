package antigravity

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// appDir is agy's own folder in a --gemini-dir: its login, settings,
// conversations and logs.
const appDir = "antigravity-cli"

// loginFiles are the files agy keeps a Google sign-in in with file storage
// (AGY_CLI_FORCE_FILE_TOKEN_STORAGE), under appDir. Socrates only looks
// whether one is there: what is in it belongs to the Antigravity runtime.
var loginFiles = []string{"antigravity-oauth-token", "jetski-standalone-oauth-token"}

// SignedIn reports whether an account's folder holds agy's login.
func SignedIn(home string) bool {
	for _, name := range loginFiles {
		if fi, err := os.Stat(filepath.Join(GeminiDir(home), appDir, name)); err == nil && fi.Mode().IsRegular() && fi.Size() > 0 {
			return true
		}
	}
	return false
}

// SharedDirs are the folders under appDir every account of a data folder
// shares, so that a conversation started on one account goes on on another
// (an account switch): the conversations and what agy keeps beside each
// (its brain: plans, task lists, artifacts). Everything else - the login,
// the settings, the logs - stays the account's own.
var SharedDirs = []string{"conversations", "brain"}

// PrepareHome makes home an account's folder: its .gemini/antigravity-cli
// with SharedDirs as relative symlinks into shared (<data>/agents/antigravity),
// creating what is missing. A real folder already there is moved into the
// shared one first, file by file, without overwriting anything there. It is
// safe to call on every launch.
func PrepareHome(home, shared string) error {
	app := filepath.Join(GeminiDir(home), appDir)
	if err := os.MkdirAll(app, 0o700); err != nil {
		return err
	}
	if err := os.MkdirAll(shared, 0o700); err != nil {
		return err
	}
	// A link is resolved from where it physically is: with a folder on the
	// way that is itself a link, a path relative to the named one would
	// point elsewhere (agy then fails every save with "file exists").
	var err error
	if app, err = filepath.EvalSymlinks(app); err != nil {
		return err
	}
	if shared, err = filepath.EvalSymlinks(shared); err != nil {
		return err
	}
	for _, name := range SharedDirs {
		target := filepath.Join(shared, name)
		if err := os.MkdirAll(target, 0o700); err != nil {
			return err
		}
		link := filepath.Join(app, name)
		rel, err := filepath.Rel(app, target)
		if err != nil {
			return err
		}
		fi, err := os.Lstat(link)
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			return err
		case fi.Mode()&fs.ModeSymlink != 0:
			if dest, _ := os.Readlink(link); dest == rel {
				continue
			}
			if err := os.Remove(link); err != nil {
				return err
			}
		case fi.IsDir():
			if err := mergeInto(link, target); err != nil {
				return fmt.Errorf("move %s into %s: %w", link, target, err)
			}
		default:
			return fmt.Errorf("%s is a file, not a folder", link)
		}
		if err := os.Symlink(rel, link); err != nil {
			return err
		}
	}
	return nil
}

// mergeInto moves every file under src to the same place under dst, keeps
// what dst already has, and removes src once it is empty.
func mergeInto(src, dst string) error {
	err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		to := filepath.Join(dst, rel)
		if _, err := os.Lstat(to); err == nil {
			return fmt.Errorf("%s exists in both", rel)
		}
		if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
			return err
		}
		return os.Rename(path, to)
	})
	if err != nil {
		return err
	}
	return os.RemoveAll(src)
}
