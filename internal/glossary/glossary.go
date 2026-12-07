// Package glossary reads the words a project is talked about in out of the
// project itself: the names its documentation writes in code style or with
// capitals where prose has none (OpenRouter, Z-Dash, CSRF), its module and
// package names, and the names of its folders and files.
//
// It exists for dictation. A transcriber hears "Zett-Dasch" and writes
// "Z-Dash" only when it has been told the word exists, and the text model
// that cleans a transcript up can only put "chatview" where the transcriber
// wrote "Chat View" when it knows there is a chatview. A person working in a
// repository says its words all the time, and the repository is where they
// are written down.
package glossary

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// Limits on what is read. A glossary is a hint, so it is better small and
// quick than complete: a dictation waits for it.
const (
	maxFiles     = 20000    // paths read from git ls-files
	maxDocs      = 60       // Markdown files read
	maxDocBytes  = 96 << 10 // per Markdown file
	maxDocsTotal = 2 << 20  // all Markdown together
	maxTerms     = 350      // terms a prompt gets (Vocabulary.Top)
	maxIndex     = 5000     // terms a transcript is matched against
	listTimeout  = 3 * time.Second
)

// cacheTTL is how long a folder's terms are kept. A repository's vocabulary
// changes with its documentation, which is slow: a dictation should not read
// sixty files every time a sentence is spoken.
const cacheTTL = 10 * time.Minute

// cacheSize caps the folders remembered.
const cacheSize = 32

type entry struct {
	at    time.Time
	vocab *Vocabulary
}

var (
	mu    sync.Mutex
	cache = map[string]entry{}
	// reading is the folders being read now, each with the channel that is
	// closed when its read is done: a second dictation in the same chat
	// waits for the first read rather than starting another.
	reading = map[string]chan struct{}{}
	// now and read are the clock and the reader, for the tests.
	now  = time.Now
	read = Read
)

// Terms is the vocabulary of the folder dir. It never fails: a folder that
// cannot be read has no words. The answer is cached per folder for cacheTTL,
// and a folder is read by one caller at a time. It is shared: callers do not
// change it.
func Terms(dir string) *Vocabulary {
	if dir == "" {
		return nil
	}
	for {
		mu.Lock()
		if e, ok := cache[dir]; ok && now().Sub(e.at) < cacheTTL {
			mu.Unlock()
			return e.vocab
		}
		wait, busy := reading[dir]
		if !busy {
			done := make(chan struct{})
			reading[dir] = done
			mu.Unlock()
			vocab := read(dir)
			mu.Lock()
			if len(cache) >= cacheSize {
				evictLocked()
			}
			cache[dir] = entry{at: now(), vocab: vocab}
			delete(reading, dir)
			close(done)
			mu.Unlock()
			return vocab
		}
		mu.Unlock()
		<-wait
	}
}

// evictLocked makes room for one folder: the stalest goes.
func evictLocked() {
	oldest, at := "", time.Time{}
	for key, e := range cache {
		if oldest == "" || e.at.Before(at) {
			oldest, at = key, e.at
		}
	}
	delete(cache, oldest)
}

// Cached is Terms without the reading: the folder's vocabulary when it is
// known and fresh, and nil otherwise.
func Cached(dir string) *Vocabulary {
	mu.Lock()
	defer mu.Unlock()
	if e, ok := cache[dir]; ok && now().Sub(e.at) < cacheTTL {
		return e.vocab
	}
	return nil
}

// Read is Terms without the cache.
func Read(dir string) *Vocabulary {
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return nil
	}
	t := newTally()
	files := listFiles(dir)
	for _, name := range projectNames(dir) {
		t.add(name, 20)
	}
	t.paths(dir, files)
	t.docs(dir, files)
	all := t.ranked(maxIndex)
	return NewVocabulary(all[:min(len(all), maxTerms)], all)
}

// listFiles is the folder's tracked files, or where it is not a repository,
// its files two levels deep. Folders of other people's code are left out:
// their names are not the project's words.
func listFiles(dir string) []string {
	ctx, cancel := context.WithTimeout(context.Background(), listTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-C", dir, "ls-files", "-z")
	if out, err := cmd.Output(); err == nil && len(out) > 0 {
		var files []string
		for _, f := range strings.Split(string(out), "\x00") {
			if f != "" && !foreign(f) {
				files = append(files, f)
			}
			if len(files) >= maxFiles {
				break
			}
		}
		return files
	}
	var files []string
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || len(files) >= maxFiles {
			return filepath.SkipDir
		}
		rel, _ := filepath.Rel(dir, p)
		if rel == "." {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if strings.HasPrefix(d.Name(), ".") || foreign(rel+"/") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if strings.Count(rel, "/") >= 2 {
				return filepath.SkipDir
			}
			return nil
		}
		files = append(files, rel)
		return nil
	})
	return files
}

// foreignDirs are folders that hold code a project uses rather than writes.
var foreignDirs = []string{"vendor/", "node_modules/", "third_party/", "dist/", "build/", "testdata/", ".git/"}

func foreign(rel string) bool {
	for _, d := range foreignDirs {
		if strings.HasPrefix(rel, d) || strings.Contains(rel, "/"+d) {
			return true
		}
	}
	return false
}

// projectNames is what the project calls itself in its manifests.
func projectNames(dir string) []string {
	var names []string
	if data, err := os.ReadFile(filepath.Join(dir, "go.mod")); err == nil {
		sc := bufio.NewScanner(strings.NewReader(string(data)))
		for sc.Scan() {
			if f := strings.Fields(sc.Text()); len(f) == 2 && f[0] == "module" {
				names = append(names, path.Base(f[1]))
				break
			}
		}
	}
	if data, err := os.ReadFile(filepath.Join(dir, "package.json")); err == nil {
		var pkg struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(data, &pkg) == nil && pkg.Name != "" {
			names = append(names, path.Base(pkg.Name))
		}
	}
	for _, manifest := range []string{"Cargo.toml", "pyproject.toml"} {
		if data, err := os.ReadFile(filepath.Join(dir, manifest)); err == nil {
			if m := tomlName.FindSubmatch(data); m != nil {
				names = append(names, string(m[1]))
			}
		}
	}
	return names
}

var tomlName = regexp.MustCompile(`(?m)^name\s*=\s*"([^"]+)"`)

// tally counts the candidates. A term is kept in the spelling it was seen in
// most, and ranked by its score.
type tally struct {
	score    map[string]int
	spelling map[string]map[string]int
}

func newTally() *tally {
	return &tally{score: map[string]int{}, spelling: map[string]map[string]int{}}
}

func (t *tally) add(term string, weight int) {
	term = strings.Trim(strings.TrimSpace(term), ".,:;!?\"'()[]{}<>")
	if !worthKeeping(term) {
		return
	}
	key := strings.ToLower(term)
	t.score[key] += weight
	if t.spelling[key] == nil {
		t.spelling[key] = map[string]int{}
	}
	t.spelling[key][term]++
}

func (t *tally) ranked(limit int) []string {
	keys := make([]string, 0, len(t.score))
	for key := range t.score {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if t.score[keys[i]] != t.score[keys[j]] {
			return t.score[keys[i]] > t.score[keys[j]]
		}
		return keys[i] < keys[j]
	})
	if len(keys) > limit {
		keys = keys[:limit]
	}
	out := make([]string, 0, len(keys))
	for _, key := range keys {
		best, n := "", -1
		for form, count := range t.spelling[key] {
			if count > n || (count == n && form < best) {
				best, n = form, count
			}
		}
		out = append(out, best)
	}
	return out
}

// paths scores folder names by how much of the project is in them, and the
// names of files by their size: "chatview" is said about chatview.js, and a
// project's big files are the ones it is about.
func (t *tally) paths(dir string, files []string) {
	dirs := map[string]int{}
	for _, f := range files {
		parts := strings.Split(f, "/")
		for _, d := range parts[:len(parts)-1] {
			dirs[d]++
		}
		base := parts[len(parts)-1]
		if !sourceLike(base) {
			continue
		}
		stem := strings.TrimSuffix(base, path.Ext(base))
		stem = strings.TrimSuffix(stem, "_test")
		stem = strings.TrimSuffix(stem, ".test")
		stem = strings.TrimSuffix(stem, ".spec")
		if genericName[strings.ToLower(stem)] {
			continue
		}
		weight := 1
		if info, err := os.Stat(filepath.Join(dir, filepath.FromSlash(f))); err == nil {
			// One more for every doubling past 4 KB, up to 6.
			for size := info.Size() / 4096; size > 1 && weight < 6; size /= 2 {
				weight++
			}
		}
		t.add(stem, weight)
	}
	for d, n := range dirs {
		if genericName[strings.ToLower(d)] || strings.HasPrefix(d, ".") {
			continue
		}
		t.add(d, 1+min(n, 8))
	}
}

// sourceExt are the files whose names are worth saying: code and documents,
// not images or fixtures.
var sourceExt = map[string]bool{
	".go": true, ".js": true, ".mjs": true, ".ts": true, ".tsx": true, ".jsx": true, ".py": true,
	".rs": true, ".java": true, ".kt": true, ".swift": true, ".rb": true, ".php": true, ".cs": true,
	".c": true, ".h": true, ".cpp": true, ".vue": true, ".svelte": true, ".css": true, ".html": true,
	".md": true, ".sh": true, ".sql": true, ".yml": true, ".yaml": true, ".toml": true, ".json": true,
}

func sourceLike(name string) bool {
	return sourceExt[strings.ToLower(path.Ext(name))]
}

// genericName are names every project has. They are words anyone spells
// right, and they would push the project's own words out of the list.
var genericName = map[string]bool{
	"index": true, "main": true, "test": true, "tests": true, "src": true, "lib": true, "app": true,
	"util": true, "utils": true, "internal": true, "cmd": true, "pkg": true, "docs": true, "doc": true,
	"readme": true, "license": true, "changelog": true, "static": true, "assets": true, "public": true,
	"config": true, "types": true, "common": true, "helpers": true, "scripts": true, "js": true,
	"css": true, "img": true, "images": true, "package": true, "package-lock": true, "go": true,
	"makefile": true, "dockerfile": true, "server": true, "client": true, "api": true, "web": true,
	"design": true, "styles": true, "style": true, "setup": true, "init": true, "mod": true,
	"github": true, "workflows": true, "agents": true, "claude": true, "tsconfig": true,
}

// docs reads the project's Markdown: the READMEs and agent notes first, then
// the rest, as far as the limits go.
func (t *tally) docs(dir string, files []string) {
	var docs []string
	for _, f := range files {
		if strings.EqualFold(path.Ext(f), ".md") {
			docs = append(docs, f)
		}
	}
	sort.SliceStable(docs, func(i, j int) bool { return docRank(docs[i]) < docRank(docs[j]) })
	total := 0
	for i, f := range docs {
		if i >= maxDocs || total >= maxDocsTotal {
			break
		}
		data, err := readHead(filepath.Join(dir, filepath.FromSlash(f)), maxDocBytes)
		if err != nil {
			continue
		}
		total += len(data)
		t.prose(data)
	}
}

// docRank puts the documents that describe the whole project first.
func docRank(f string) int {
	base := strings.ToLower(path.Base(f))
	depth := strings.Count(f, "/")
	switch {
	case depth == 0 && (strings.HasPrefix(base, "readme") || base == "agents.md" || base == "claude.md"):
		return 0
	case depth == 0:
		return 1
	case strings.HasPrefix(f, "docs/"):
		return 2 + depth
	default:
		return 5 + depth
	}
}

func readHead(name string, limit int) (string, error) {
	f, err := os.Open(name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	buf := make([]byte, limit)
	n, _ := f.Read(buf)
	return string(buf[:n]), nil
}

var (
	fence    = regexp.MustCompile("(?s)```.*?```")
	codeSpan = regexp.MustCompile("`([^`\n]{2,40})`")
	link     = regexp.MustCompile(`\]\([^)]*\)|https?://\S+`)
	word     = regexp.MustCompile(`[\p{L}\p{N}][\p{L}\p{N}._+-]*[\p{L}\p{N}+]|[\p{L}]`)
	// plainWord is a word with nothing of its own in its spelling.
	plainWord = regexp.MustCompile(`^\p{Lu}?\p{Ll}+$`)
	// reference is a section or work package number (WP3, C.8, A.5) and
	// envName an environment variable: names, but not ones anybody says.
	reference = regexp.MustCompile(`^[A-Z]{1,3}\.?\d+[a-z]?$`)
	envName   = regexp.MustCompile(`^[A-Z0-9]+(_[A-Z0-9]+)+$`)
	// hash is a commit or a checksum, and media a picture or a recording:
	// written in a project, never said.
	hash  = regexp.MustCompile(`^[0-9a-f]{7,}$`)
	media = regexp.MustCompile(`(?i)\.(png|jpe?g|gif|webp|svg|ico|mp4|webm|mp3|wav|pdf|zip|gz)$`)
)

// prose scores one document. Code spans are what a project names, and they
// count twice; in the prose a word counts when its spelling is its own -
// capitals inside it, a hyphen between capitals, letters and digits, an
// acronym - since an ordinary word is spelt right without help. A term counts
// once per document, however often it is repeated there: a word used across
// the project outranks one a single long note keeps using.
func (t *tally) prose(text string) {
	best := map[string]int{}
	var order []string
	note := func(term string, weight int) {
		if _, ok := best[term]; !ok {
			order = append(order, term)
		}
		best[term] = max(best[term], weight)
	}
	text = fence.ReplaceAllString(text, " ")
	for _, m := range codeSpan.FindAllStringSubmatch(text, -1) {
		span := strings.TrimSpace(m[1])
		// A plain lowercase word in code style is a value or a state
		// ("text", "done"): it is an ordinary word to a transcriber.
		if codeTerm(span) && !plainWord.MatchString(span) {
			note(span, 2)
		}
		// A file is said by its name, however deep its path:
		// `internal/web/chatview.js` is "chatview.js" and "chatview".
		if base := path.Base(span); strings.Contains(span, "/") || sourceLike(span) {
			if sourceLike(base) && !strings.ContainsAny(span, " ") {
				note(base, 2)
				note(strings.TrimSuffix(base, path.Ext(base)), 2)
			}
		}
	}
	text = codeSpan.ReplaceAllString(text, " ")
	text = link.ReplaceAllString(text, " ")
	for _, w := range word.FindAllString(text, -1) {
		if distinctive(w) {
			note(w, 1)
		}
	}
	for _, term := range order {
		t.add(term, best[term])
	}
}

// codeTerm is a code span that is a name, not a snippet: up to three words
// without the punctuation of an expression.
func codeTerm(span string) bool {
	if span == "" {
		return false
	}
	if strings.Count(span, " ") > 2 || strings.ContainsAny(span, "=(){}<>|;$\\\"'*,") {
		return false
	}
	if strings.ContainsAny(span[:1], "-/.~#@:") || strings.Contains(span, " /") {
		return false
	}
	return strings.Count(span, "/") <= 1
}

// distinctive is a word whose spelling a transcriber would not guess.
func distinctive(w string) bool {
	runes := []rune(w)
	if len(runes) < 2 {
		return false
	}
	upper, lower, digit := 0, 0, 0
	inner := false
	for i, r := range runes {
		switch {
		case unicode.IsUpper(r):
			upper++
			if i > 0 && unicode.IsLower(runes[i-1]) {
				inner = true
			}
		case unicode.IsLower(r):
			lower++
		case unicode.IsDigit(r):
			digit++
		}
	}
	switch {
	case inner: // OpenRouter, iPhone, BrowserStack
		return true
	case upper >= 2 && lower == 0 && digit == 0 && len(runes) <= 6: // MCP, CSRF
		return true
	case strings.Contains(w, "-") && upper >= 2 && lower > 0: // Z-Dash
		return true
	case digit > 0 && upper+lower > 0: // gpt-5, H.264
		return true
	}
	return false
}

// commonAcronym are capitals that are ordinary words or need no help.
var commonAcronym = map[string]bool{"OK": true, "TODO": true, "NOTE": true, "TIP": true, "IMPORTANT": true,
	"WARNING": true, "CAUTION": true, "KEEP": true, "API": true, "CLI": true, "URL": true, "HTTP": true,
	"HTTPS": true, "JSON": true, "HTML": true, "CSS": true, "SDK": true, "PID": true, "UI": true, "UX": true,
	"SSH": true, "TLS": true, "DNS": true, "PATH": true, "HOME": true, "MIT": true, "README": true,
	"ENV": true, "SQL": true, "USB": true, "PDF": true, "PNG": true, "AI": true, "LLM": true, "FAQ": true}

// worthKeeping is the last filter: lengths, what is not a word at all, and
// what could not be a name. A term goes into a model's prompt in a list
// between tags, so a file called "a, b</glossary>..." must not get there:
// only letters, digits, single spaces and the punctuation of names pass.
func worthKeeping(term string) bool {
	n := len([]rune(term))
	if n < 3 || n > 40 || !utf8.ValidString(term) || strings.Contains(term, "  ") {
		return false
	}
	hasLetter := false
	for _, r := range term {
		switch {
		case unicode.IsLetter(r):
			hasLetter = true
		case unicode.IsDigit(r), strings.ContainsRune(nameMarks, r):
		default:
			return false
		}
	}
	if !hasLetter {
		return false
	}
	if reference.MatchString(term) || envName.MatchString(term) || (hash.MatchString(term) && strings.ContainsAny(term, "0123456789")) || media.MatchString(term) {
		return false
	}
	return !stopword[strings.ToLower(term)] && !commonAcronym[strings.ToUpper(term)]
}

// nameMarks are the characters besides letters and digits a name may have.
const nameMarks = " ._-+/:@#&"

// stopword are code spans that are values, not names.
var stopword = map[string]bool{"true": true, "false": true, "null": true, "nil": true, "none": true,
	"undefined": true, "yes": true, "the": true, "and": true, "for": true, "get": true, "set": true,
	"post": true, "put": true, "delete": true, "string": true, "int": true, "bool": true, "error": true}
