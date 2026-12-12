package skills

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type memKV map[string]string

func (m memKV) GetJSON(key string, out any) error {
	v, ok := m[key]
	if !ok {
		return os.ErrNotExist
	}
	return json.Unmarshal([]byte(v), out)
}

func (m memKV) SetJSON(key string, in any) error {
	b, err := json.Marshal(in)
	m[key] = string(b)
	return err
}

const skillMD = "---\nname: frontend-design\ndescription: Make good UI.\n---\nBe bold.\n"

func TestParseGitHub(t *testing.T) {
	cases := map[string]GitHubSource{
		"https://github.com/anthropics/skills/tree/main/skills/frontend-design":  {"anthropics", "skills", "main", "skills/frontend-design"},
		"github.com/anthropics/skills/blob/main/skills/frontend-design/SKILL.md": {"anthropics", "skills", "main", "skills/frontend-design"},
		"https://github.com/o/r":             {"o", "r", "", ""},
		"https://github.com/o/r.git":         {"o", "r", "", ""},
		"https://github.com/o/r/tree/HEAD/x": {"o", "r", "", "x"},
	}
	for in, want := range cases {
		got, err := ParseGitHub(in)
		if err != nil || got != want {
			t.Errorf("ParseGitHub(%q) = %+v, %v; want %+v", in, got, err, want)
		}
	}
	for _, bad := range []string{"https://gitlab.com/o/r", "https://github.com/o", "https://github.com/o/r/issues/1"} {
		if _, err := ParseGitHub(bad); err == nil {
			t.Errorf("%q passed", bad)
		}
	}
	if s := (GitHubSource{"o", "r", "", "x"}).String(); s != "https://github.com/o/r/tree/HEAD/x" {
		t.Errorf("String = %q", s)
	}
}

func tarball(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range files {
		mode := int64(0o644)
		if strings.HasSuffix(name, ".sh") {
			mode = 0o755
		}
		if err := tw.WriteHeader(&tar.Header{Name: "o-r-abc/" + name, Mode: mode, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

// A skill comes in from a repository's tarball: its folder, with its
// scripts still programs; a folder with several asks for one of them.
func TestFromGitHubAndInstall(t *testing.T) {
	body := tarball(t, map[string]string{
		"README.md":                          "repo",
		"skills/frontend-design/SKILL.md":    skillMD,
		"skills/frontend-design/LICENSE.txt": "Apache",
		"skills/frontend-design/bin/run.sh":  "#!/bin/sh\n",
		"skills/other/SKILL.md":              "---\nname: other\ndescription: x\n---\n",
	})
	var asked string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = r.URL.Path
		_, _ = w.Write(body)
	}))
	defer srv.Close()
	old := Codeload
	Codeload = srv.URL
	defer func() { Codeload = old }()

	files, source, err := FromGitHub(context.Background(), "https://github.com/o/r/tree/main/skills/frontend-design")
	if err != nil {
		t.Fatal(err)
	}
	if asked != "/o/r/tar.gz/main" || source != "https://github.com/o/r/tree/main/skills/frontend-design" || len(files) != 3 {
		t.Fatalf("asked %q, source %q, files %+v", asked, source, files)
	}
	if _, _, err := FromGitHub(context.Background(), "https://github.com/o/r/tree/main/skills"); err == nil ||
		!strings.Contains(err.Error(), "2 skills") {
		t.Fatalf("a folder of two: %v", err)
	}

	lib := &Library{Dir: filepath.Join(t.TempDir(), "skills"), KV: memKV{}}
	entry, err := lib.Install(files, source)
	if err != nil {
		t.Fatal(err)
	}
	if entry.Name != "frontend-design" || entry.Description != "Make good UI." || entry.Files != 3 || entry.Source != source {
		t.Fatalf("entry = %+v", entry)
	}
	fi, err := os.Stat(filepath.Join(lib.Dir, "frontend-design", "bin", "run.sh"))
	if err != nil || fi.Mode()&0o111 == 0 {
		t.Fatalf("run.sh: %v %v", fi, err)
	}
	if err := lib.SetDefault("frontend-design", true); err != nil {
		t.Fatal(err)
	}
	// Again: the files are replaced, In every chat stays.
	var only []File
	for _, f := range files {
		if f.Path == "SKILL.md" {
			only = append(only, f)
		}
	}
	if _, err := lib.Install(only, source); err != nil {
		t.Fatal(err)
	}
	shared := lib.Shared()
	if len(shared) != 1 || !shared[0].Default || shared[0].Dir != filepath.Join(lib.Dir, "frontend-design") {
		t.Fatalf("shared = %+v", shared)
	}
	if list, _ := lib.List(); list[0].Files != 1 {
		t.Fatalf("list = %+v", list)
	}
	if _, body, err := lib.Get("frontend-design"); err != nil || body != skillMD {
		t.Fatalf("get: %q %v", body, err)
	}
	if err := lib.Remove("frontend-design"); err != nil {
		t.Fatal(err)
	}
	if list, _ := lib.List(); len(list) != 0 {
		t.Fatalf("after remove: %+v", list)
	}
	if err := lib.Remove("../x"); err != ErrNotFound {
		t.Fatalf("remove ../x: %v", err)
	}
}

func TestFromZip(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range map[string]string{
		"frontend-design/SKILL.md":     skillMD,
		"frontend-design/ref/notes.md": "notes",
		"__MACOSX/frontend-design/._x": "junk",
	} {
		w, _ := zw.Create(name)
		_, _ = w.Write([]byte(body))
	}
	zw.Close()
	files, err := FromZip(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 || files[0].Path != "SKILL.md" || files[1].Path != "ref/notes.md" {
		t.Fatalf("files = %+v", files)
	}
	if _, err := FromZip([]byte("nope")); err == nil {
		t.Fatal("not a zip passed")
	}
}

func TestInstallRefuses(t *testing.T) {
	lib := &Library{Dir: t.TempDir(), KV: memKV{}}
	if _, err := lib.Install([]File{{Path: "README.md", Data: []byte("x")}}, ""); err == nil {
		t.Fatal("no SKILL.md passed")
	}
	if _, err := lib.Install([]File{{Path: "SKILL.md", Data: []byte("---\nname: Bad Name\n---\n")}}, ""); err == nil {
		t.Fatal("a bad name passed")
	}
	// A path that would leave the skill stays inside it.
	if _, err := lib.Install([]File{{Path: "SKILL.md", Data: []byte(skillMD)}, {Path: "../../evil", Data: []byte("x")}}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(lib.Dir, "frontend-design", "evil")); err != nil {
		t.Fatalf("../../evil did not stay inside: %v", err)
	}
}
