//go:build linux

package server

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/saschazesiger/SocratesAgent/internal/config"
)

// A chat works in one of Admin's Folders (REPOS.md §4.4) on any server, not
// only with SOCRATES_FOLDER_CHATS: a folder another tool keeps in sync is
// a place chats share. A path that is not one of them is refused, and a
// typed-in folder still needs the variable.
func TestAChatWorksInOneOfAdminsFolders(t *testing.T) {
	t.Setenv("SOCRATES_FOLDER_CHATS", "")
	c := newChatEnv(t, time.Hour)
	synced := filepath.Join(t.TempDir(), "onedrive")
	gone := filepath.Join(t.TempDir(), "unmounted")
	if err := os.MkdirAll(synced, 0o755); err != nil {
		t.Fatal(err)
	}
	mcp := `{"mcpServers":{"notes":{"command":"notes-mcp"}}}`
	if err := os.WriteFile(filepath.Join(synced, ".mcp.json"), []byte(mcp), 0o600); err != nil {
		t.Fatal(err)
	}
	next := c.srv.Settings()
	next.Workspace.Presets = []config.PresetDir{{Label: "OneDrive", Path: synced}, {Label: "Archive", Path: gone}}
	if err := c.srv.saveSettings(next); err != nil {
		t.Fatal(err)
	}
	create := func(id, mode, dir string) (int, map[string]any) {
		return c.post(t, "/api/chats", map[string]any{"client_id": id, "harness": "fake", "workdir_mode": mode, "workdir": dir})
	}

	// A trailing slash is the same folder.
	code, body := create("preset-1", "preset", synced+"/")
	if code != http.StatusCreated {
		t.Fatalf("a chat in an Admin folder: %d %v", code, body)
	}
	if s := sessionOf(t, body); s["workdir"] != synced || s["workdir_mode"] != "preset" || s["repo"] != nil {
		t.Fatalf("the chat's folder: %v", s)
	}

	for _, refused := range []struct {
		name, mode, dir, words string
	}{
		{"a folder Admin does not name", "preset", t.TempDir(), "not one of the folders"},
		{"an Admin folder that is not there", "preset", gone, "not there"},
		{"a typed-in folder", "custom", synced, "typed-in folder is not taken"},
	} {
		code, body := create("refused-"+refused.mode+"-"+filepath.Base(refused.dir), refused.mode, refused.dir)
		if msg, _ := body["error"].(string); code != http.StatusBadRequest || !strings.Contains(msg, refused.words) {
			t.Errorf("%s: %d %v", refused.name, code, body)
		}
	}

	// The sheet's previews of the folder: its agents and its MCP servers.
	res, got := c.do(t, c.client, "GET", "/api/harnesses/folder?workdir_mode=preset&workdir="+url.QueryEscape(synced), "")
	if res.StatusCode != http.StatusOK || got["workdir"] != synced {
		t.Fatalf("the folder's agents: %d %v", res.StatusCode, got)
	}
	res, got = c.do(t, c.client, "GET", "/api/mcp?workdir_mode=preset&workdir="+url.QueryEscape(synced), "")
	raw, _ := json.Marshal(withoutBuiltinMCP(got["servers"]))
	if res.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"name":"notes"`) {
		t.Fatalf("the folder's MCP servers: %d %s", res.StatusCode, raw)
	}
}

// Admin's Folders are saved with a warning when one is not there (a mount
// that is down), and refused when one is not an absolute path or is a place
// an agent is never given.
func TestAdminsFoldersAreChecked(t *testing.T) {
	e := signedIn(t)
	here := t.TempDir()
	gone := filepath.Join(t.TempDir(), "later")
	put := func(folders ...config.PresetDir) (int, map[string]any) {
		raw, _ := json.Marshal(map[string]any{"settings": map[string]any{"workspace": map[string]any{"presets": folders}}})
		res, body := e.do(t, e.client, "PUT", "/api/settings", string(raw))
		return res.StatusCode, body
	}
	code, body := put(config.PresetDir{Label: "Here", Path: here + "/"}, config.PresetDir{Path: gone})
	if code != http.StatusOK {
		t.Fatalf("saving the folders: %d %v", code, body)
	}
	saved := e.srv.Settings().Workspace.Presets
	if len(saved) != 2 || saved[0].Path != here || saved[1].Label != "later" {
		t.Fatalf("the folders saved: %+v", saved)
	}
	missing, _ := body["missing_folders"].([]any)
	warnings, _ := body["warnings"].([]any)
	if len(missing) != 1 || missing[0] != gone || len(warnings) != 1 {
		t.Fatalf("a folder that is not there: %v", body)
	}
	_, got := e.do(t, e.client, "GET", "/api/settings", "")
	if list, _ := got["missing_folders"].([]any); len(list) != 1 || list[0] != gone {
		t.Fatalf("the settings say which folder is missing: %v", got["missing_folders"])
	}
	for _, bad := range []string{"relative/path", "/", "/proc/self"} {
		if code, body := put(config.PresetDir{Label: "Bad", Path: bad}); code != http.StatusBadRequest {
			t.Errorf("the folder %q: %d %v", bad, code, body)
		}
	}
	if got := e.srv.Settings().Workspace.Presets; !slices.Equal(got, saved) {
		t.Fatalf("a refused save changed the folders: %+v", got)
	}
}
