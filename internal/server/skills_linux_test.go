//go:build linux

package server

import (
	"archive/zip"
	"bytes"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/saschazesiger/SocratesAgent/internal/agenthost"
)

func skillZip(t *testing.T, name, desc string) string {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create(name + "/SKILL.md")
	_, _ = fmt.Fprintf(w, "---\nname: %s\ndescription: %s\n---\nDo it well.\n", name, desc)
	zw.Close()
	return buf.String()
}

func skillNames(body map[string]any) string {
	var out []string
	list, _ := body["skills"].([]any)
	for _, s := range list {
		m := s.(map[string]any)
		out = append(out, fmt.Sprintf("%s:%s:%v:%v", m["name"], m["from"], m["default"], m["on"]))
	}
	return strings.Join(out, " ")
}

// Admin's library takes a skill as a ZIP file; In every chat decides
// whether a chat has it, beside the folder's own skills. A chat switches
// either for itself, the new session sheet does it as the chat is made, and
// the agent starts with exactly the skills that are on.
func TestSkillsFromTheLibraryAndTheFolder(t *testing.T) {
	c := newChatEnv(t, time.Hour)
	next := c.srv.Settings()
	next.Workspace.AllowCustom = true
	if err := c.srv.saveSettings(next); err != nil {
		t.Fatal(err)
	}
	for _, s := range []struct{ name, desc string }{{"design", "Design UI."}, {"review", "Review code."}} {
		res, got := c.do(t, c.client, "POST", "/api/skills/library/upload", skillZip(t, s.name, s.desc))
		if res.StatusCode != http.StatusOK || got["skill"].(map[string]any)["name"] != s.name {
			t.Fatalf("upload %s: %d %v", s.name, res.StatusCode, got)
		}
	}
	if res, got := c.do(t, c.client, "POST", "/api/skills/library/upload", "not a zip"); res.StatusCode != http.StatusBadRequest {
		t.Fatalf("a bad upload: %d %v", res.StatusCode, got)
	}
	if code, got := c.post(t, "/api/skills/library/design", map[string]any{"default": true}); code != http.StatusOK {
		t.Fatalf("default: %d %v", code, got)
	}
	res, got := c.do(t, c.client, "GET", "/api/skills/library", "")
	if res.StatusCode != http.StatusOK || fmt.Sprint(got["skills"]) == "" ||
		!strings.Contains(fmt.Sprint(got["skills"]), "default:true") || !strings.Contains(fmt.Sprint(got["skills"]), "source:upload") {
		t.Fatalf("library: %d %v", res.StatusCode, got)
	}
	res, got = c.do(t, c.client, "GET", "/api/skills/library/design", "")
	if res.StatusCode != http.StatusOK || !strings.Contains(got["body"].(string), "Do it well.") {
		t.Fatalf("get: %d %v", res.StatusCode, got)
	}
	if code, got := c.post(t, "/api/skills/library/design/update", map[string]any{}); code != http.StatusBadRequest {
		t.Fatalf("update of an upload: %d %v", code, got)
	}

	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".claude", "skills", "house"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".claude", "skills", "house", "SKILL.md"),
		[]byte("---\nname: house\ndescription: The house style.\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, got = c.do(t, c.client, "GET", "/api/skills?workdir_mode=custom&workdir="+url.QueryEscape(dir), "")
	if res.StatusCode != http.StatusOK || skillNames(got) != "design:admin:true:true house:folder:true:true review:admin:false:false" {
		t.Fatalf("the sheet's skills: %d %v", res.StatusCode, got)
	}

	code, body := c.post(t, "/api/chats", map[string]any{"client_id": "create-" + t.Name(), "harness": "fake",
		"workdir_mode": "custom", "workdir": dir, "skills": map[string]bool{"design": true, "house": false, "gone": true}})
	if code != http.StatusCreated {
		t.Fatalf("create: %d %v", code, body)
	}
	id := body["session"].(map[string]any)["id"].(string)
	if got := c.reply(t, id, "m1", "/skills"); !strings.Contains(got, "skills on: [design]; off: [house,review]") {
		t.Fatalf("the agent's skills: %q", got)
	}
	if code, got := c.post(t, "/api/chats/"+id+"/skills", map[string]any{"name": "review", "on": true}); code != http.StatusOK ||
		skillNames(got) != "design:admin:true:true house:folder:true:false review:admin:false:true" {
		t.Fatalf("review on: %d %v", code, got)
	}
	if code, got := c.post(t, "/api/chats/"+id+"/skills", map[string]any{"name": "nope", "on": true}); code != http.StatusBadRequest {
		t.Fatalf("a skill the chat does not have: %d %v", code, got)
	}
	c.waitHostGone(t, id)
	if got := c.reply(t, id, "m2", "/skills"); !strings.Contains(got, "skills on: [design,review]; off: [house]") {
		t.Fatalf("the agent's skills after the switch: %q", got)
	}
	spec, err := agenthost.ReadSpec(c.data, id)
	if err != nil || len(spec.Skills) != 2 || fmt.Sprint(spec.SkillChoices) != "map[house:false review:true]" {
		t.Fatalf("the spec: %+v %v", spec.SkillChoices, err)
	}
	res, got = c.do(t, c.client, "GET", "/api/sessions/"+id+"/skills", "")
	if res.StatusCode != http.StatusOK || !strings.Contains(fmt.Sprint(got["skills"]), "where:.claude/skills/house") {
		t.Fatalf("the chat's skills: %d %v", res.StatusCode, got)
	}

	// Gone from the library, a skill is gone from the chat at its next start.
	if res, got := c.do(t, c.client, "DELETE", "/api/skills/library/review", ""); res.StatusCode != http.StatusOK ||
		strings.Contains(fmt.Sprint(got["skills"]), "review") {
		t.Fatalf("delete: %d %v", res.StatusCode, got)
	}
	if _, err := os.Stat(filepath.Join(c.data, "skills", "review")); !os.IsNotExist(err) {
		t.Fatalf("the folder stayed: %v", err)
	}
	if res, _ := c.do(t, c.client, "DELETE", "/api/skills/library/review", ""); res.StatusCode != http.StatusNotFound {
		t.Fatalf("delete again: %d", res.StatusCode)
	}
}
