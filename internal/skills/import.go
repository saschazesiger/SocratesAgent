package skills

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/saschazesiger/SocratesAgent/internal/agent"
)

// MaxArchive is the most an archive brought in may weigh: a repository's
// tarball or an uploaded ZIP file.
const MaxArchive = 100 << 20

// Codeload is where a repository's tarball is fetched from; tests point it
// elsewhere.
var Codeload = "https://codeload.github.com"

// GitHubSource is a skill's place on GitHub: a repository, a branch, tag or
// commit (empty for the default branch), and the folder in it.
type GitHubSource struct {
	Owner, Repo, Ref, Path string
}

// String is the source as a GitHub address, which is what a skill keeps as
// its Source and is updated from.
func (g GitHubSource) String() string {
	u := "https://github.com/" + g.Owner + "/" + g.Repo
	if g.Ref == "" && g.Path == "" {
		return u
	}
	ref := g.Ref
	if ref == "" {
		ref = "HEAD"
	}
	u += "/tree/" + ref
	if g.Path != "" {
		u += "/" + g.Path
	}
	return u
}

// ParseGitHub reads a GitHub address of a skill: a repository
// (github.com/owner/repo), a folder in it (…/tree/<ref>/<path>) or its
// SKILL.md (…/blob/<ref>/<path>/SKILL.md), with or without https://. The
// ref is the one segment after tree or blob.
func ParseGitHub(raw string) (GitHubSource, error) {
	raw = strings.TrimSpace(raw)
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Host != "github.com" && u.Host != "www.github.com") {
		return GitHubSource{}, errors.New("that is not an address on github.com")
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return GitHubSource{}, errors.New("the address names no repository")
	}
	g := GitHubSource{Owner: parts[0], Repo: strings.TrimSuffix(parts[1], ".git")}
	for _, p := range []string{g.Owner, g.Repo} {
		if strings.ContainsAny(p, " ?#%") || p == "." || p == ".." {
			return GitHubSource{}, errors.New("the address names no repository")
		}
	}
	if len(parts) > 2 {
		if (parts[2] != "tree" && parts[2] != "blob") || len(parts) < 4 {
			return GitHubSource{}, errors.New("give the address of a folder (…/tree/<branch>/<folder>) or of a SKILL.md")
		}
		g.Ref = parts[3]
		if g.Ref == "HEAD" {
			g.Ref = ""
		}
		rest := parts[4:]
		if len(rest) > 0 && rest[len(rest)-1] == agent.SkillFile {
			rest = rest[:len(rest)-1]
		}
		g.Path = strings.Join(rest, "/")
	}
	return g, nil
}

// FromGitHub fetches the skill at a GitHub address: the repository's
// tarball, of which the folder is taken (pickSkill).
func FromGitHub(ctx context.Context, address string) ([]File, string, error) {
	g, err := ParseGitHub(address)
	if err != nil {
		return nil, "", err
	}
	ref := g.Ref
	if ref == "" {
		ref = "HEAD"
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		Codeload+"/"+url.PathEscape(g.Owner)+"/"+url.PathEscape(g.Repo)+"/tar.gz/"+url.PathEscape(ref), nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("User-Agent", "Socrates")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("GitHub could not be reached: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound {
		return nil, "", fmt.Errorf("GitHub has no public repository %s/%s with %q", g.Owner, g.Repo, ref)
	}
	if res.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("GitHub answered %s", res.Status)
	}
	all, err := readTarGz(io.LimitReader(res.Body, MaxArchive+1))
	if err != nil {
		return nil, "", err
	}
	files, err := pickSkill(all, g.Path)
	if err != nil {
		return nil, "", err
	}
	return files, g.String(), nil
}

// FromZip reads a skill from a ZIP file: the folder in it with a SKILL.md
// (pickSkill).
func FromZip(data []byte) ([]File, error) {
	if len(data) > MaxArchive {
		return nil, fmt.Errorf("the file is larger than %d MB", MaxArchive>>20)
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, errors.New("that is not a ZIP file")
	}
	all := map[string]File{}
	var total int64
	for _, f := range zr.File {
		if f.FileInfo().IsDir() || !f.Mode().IsRegular() || len(all) > MaxFiles*4 {
			continue
		}
		name := strings.TrimPrefix(path.Clean("/"+strings.ReplaceAll(f.Name, "\\", "/")), "/")
		if name == "" || strings.HasPrefix(name, "__MACOSX/") || path.Base(name) == ".DS_Store" {
			continue
		}
		total += int64(f.UncompressedSize64)
		if total > MaxArchive {
			return nil, fmt.Errorf("the ZIP file unpacks to more than %d MB", MaxArchive>>20)
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		b, err := io.ReadAll(io.LimitReader(rc, MaxArchive))
		rc.Close()
		if err != nil {
			return nil, err
		}
		all[name] = File{Path: name, Data: b, Exec: f.Mode()&0o111 != 0}
	}
	return pickSkill(all, "")
}

// readTarGz is the regular files of a repository's tarball, by their path
// below its top folder (owner-repo-sha/).
func readTarGz(r io.Reader) (map[string]File, error) {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return nil, errors.New("GitHub's answer is not an archive")
	}
	tr := tar.NewReader(gz)
	all := map[string]File{}
	var total int64
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return all, nil
		}
		if err != nil {
			return nil, fmt.Errorf("the archive could not be read: %w", err)
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		_, name, ok := strings.Cut(h.Name, "/")
		if !ok || name == "" {
			continue
		}
		total += h.Size
		if total > MaxArchive {
			return nil, fmt.Errorf("the repository is larger than %d MB", MaxArchive>>20)
		}
		b, err := io.ReadAll(tr)
		if err != nil {
			return nil, err
		}
		all[name] = File{Path: name, Data: b, Exec: h.Mode&0o111 != 0}
	}
}

// pickSkill is the files of the one skill below dir (slash separated, ""
// for the top) of all, by their path inside the skill: dir's own when it has
// a SKILL.md, else the only folder below it that has one. More than one is
// an error that names them, so that the person picks one.
func pickSkill(all map[string]File, dir string) ([]File, error) {
	dir = strings.Trim(dir, "/")
	prefix := ""
	if dir != "" {
		prefix = dir + "/"
	}
	var found []string
	for p := range all {
		if strings.HasPrefix(p, prefix) && path.Base(p) == agent.SkillFile {
			found = append(found, strings.TrimSuffix(strings.TrimSuffix(p, agent.SkillFile), "/"))
		}
	}
	sort.Slice(found, func(i, j int) bool {
		if di, dj := strings.Count(found[i], "/"), strings.Count(found[j], "/"); di != dj {
			return di < dj
		}
		return found[i] < found[j]
	})
	switch {
	case len(found) == 0:
		where := "the archive"
		if dir != "" {
			where = dir
		}
		return nil, fmt.Errorf("there is no SKILL.md in %s", where)
	case found[0] == dir:
	case len(found) > 1:
		names := found
		if len(names) > 12 {
			names = append(names[:12:12], "…")
		}
		return nil, fmt.Errorf("there are %d skills here, so give the address of one of them: %s", len(found), strings.Join(names, ", "))
	}
	root := found[0]
	rootPrefix := ""
	if root != "" {
		rootPrefix = root + "/"
	}
	var files []File
	for p, f := range all {
		if !strings.HasPrefix(p, rootPrefix) {
			continue
		}
		f.Path = strings.TrimPrefix(p, rootPrefix)
		files = append(files, f)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	return files, nil
}
