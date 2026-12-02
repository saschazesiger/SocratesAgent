package antigravity

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestUnifiedDiffApplies checks every diff against patch(1): applied to the
// old text, it gives the new one.
func TestUnifiedDiffApplies(t *testing.T) {
	if _, err := exec.LookPath("patch"); err != nil {
		t.Skip("no patch on this machine")
	}
	lines := func(n int, f func(i int) string) string {
		var b strings.Builder
		for i := 1; i <= n; i++ {
			b.WriteString(f(i) + "\n")
		}
		return b.String()
	}
	base := lines(40, func(i int) string { return "line " + string(rune('a'+i%26)) + strings.Repeat("x", i%5) })
	cases := []struct{ name, old, new string }{
		{"one line changed", base, strings.Replace(base, "line k", "LINE K", 1)},
		{"added at the top", base, "new first\n" + base},
		{"added at the end", base, base + "new last\n"},
		{"removed in the middle", base, strings.Replace(base, "line kx\n", "", 1)},
		{"two far apart", base, strings.Replace(strings.Replace(base, "line cxx\n", "C\n", 1), "line nxxxx", "N", 1)},
		{"created", "", "a\nb\n"},
		{"emptied", "a\nb\n", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			file := filepath.Join(dir, "f.txt")
			if err := os.WriteFile(file, []byte(c.old), 0o600); err != nil {
				t.Fatal(err)
			}
			diff := unifiedDiff("f.txt", c.old, c.new, c.old == "", false)
			cmd := exec.Command("patch", "-s", "-p1", "-d", dir)
			cmd.Stdin = strings.NewReader(diff)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("patch: %v %s\n%s", err, out, diff)
			}
			got, _ := os.ReadFile(file)
			want := c.new
			if !strings.HasSuffix(want, "\n") && want != "" {
				want += "\n"
			}
			if string(got) != want {
				t.Fatalf("patched:\n%q\nwant:\n%q\ndiff:\n%s", got, want, diff)
			}
		})
	}
}

func TestDiffStat(t *testing.T) {
	d := unifiedDiff("x", "a\nb\nc\n", "a\nB\nc\nd\n", false, false)
	if add, rem := diffStat(d); add != 2 || rem != 1 {
		t.Fatalf("stat %d %d of\n%s", add, rem, d)
	}
}
