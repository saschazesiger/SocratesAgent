package antigravity

import (
	"fmt"
	"strings"
)

// unifiedDiff is a unified diff of old to new for path, with three lines of
// context, the way `diff -u` writes it: what the chat draws for an edit agy
// reports as old and new text. It is "" when nothing changed. created and
// deleted files are diffed against /dev/null.
func unifiedDiff(path, old, new string, created, deleted bool) string {
	if old == new && !created && !deleted {
		return ""
	}
	a, b := splitLines(old), splitLines(new)
	ops := lineDiff(a, b)
	from, to := "a/"+path, "b/"+path
	if created {
		from = "/dev/null"
	}
	if deleted {
		to = "/dev/null"
	}
	var out strings.Builder
	fmt.Fprintf(&out, "--- %s\n+++ %s\n", from, to)
	for _, h := range hunks(ops, 3) {
		out.WriteString(h)
	}
	return out.String()
}

// splitLines is text as lines without their ends; a text that does not end
// in a newline has its last line all the same.
func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	s = strings.TrimSuffix(s, "\n")
	return strings.Split(s, "\n")
}

// op is one line of the edit script: ' ' kept, '-' removed, '+' added, with
// the line's number in the old and in the new text (from 1).
type op struct {
	kind   byte
	text   string
	oldNum int
	newNum int
}

// lineDiff is the shortest edit script from a to b (Myers' greedy
// algorithm), with the common head and tail cut off first, so that a small
// edit in a large file costs next to nothing.
func lineDiff(a, b []string) []op {
	head := 0
	for head < len(a) && head < len(b) && a[head] == b[head] {
		head++
	}
	tail := 0
	for tail < len(a)-head && tail < len(b)-head && a[len(a)-1-tail] == b[len(b)-1-tail] {
		tail++
	}
	var ops []op
	for i := 0; i < head; i++ {
		ops = append(ops, op{' ', a[i], i + 1, i + 1})
	}
	mid := myers(a[head:len(a)-tail], b[head:len(b)-tail])
	for _, o := range mid {
		if o.oldNum > 0 {
			o.oldNum += head
		}
		if o.newNum > 0 {
			o.newNum += head
		}
		ops = append(ops, o)
	}
	for i := 0; i < tail; i++ {
		ai, bi := len(a)-tail+i, len(b)-tail+i
		ops = append(ops, op{' ', a[ai], ai + 1, bi + 1})
	}
	return ops
}

// maxEdit bounds the search: two texts further apart than this are written
// as all of one removed and all of the other added.
const maxEdit = 4000

func myers(a, b []string) []op {
	n, m := len(a), len(b)
	if n == 0 && m == 0 {
		return nil
	}
	max := n + m
	if max > maxEdit {
		return replaceAll(a, b)
	}
	offset := max
	v := make([]int, 2*max+2)
	var trace [][]int
	found := false
	for d := 0; d <= max && !found; d++ {
		snap := make([]int, len(v))
		copy(snap, v)
		trace = append(trace, snap)
		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || (k != d && v[offset+k-1] < v[offset+k+1]) {
				x = v[offset+k+1]
			} else {
				x = v[offset+k-1] + 1
			}
			y := x - k
			for x < n && y < m && a[x] == b[y] {
				x++
				y++
			}
			v[offset+k] = x
			if x >= n && y >= m {
				found = true
				break
			}
		}
	}
	// Walk back through the trace.
	var rev []op
	x, y := n, m
	for d := len(trace) - 1; d >= 0; d-- {
		vd := trace[d]
		k := x - y
		var prevK int
		if k == -d || (k != d && vd[offset+k-1] < vd[offset+k+1]) {
			prevK = k + 1
		} else {
			prevK = k - 1
		}
		prevX := vd[offset+prevK]
		prevY := prevX - prevK
		for x > prevX && y > prevY {
			rev = append(rev, op{' ', a[x-1], x, y})
			x--
			y--
		}
		if d > 0 {
			if x == prevX {
				rev = append(rev, op{'+', b[y-1], 0, y})
			} else {
				rev = append(rev, op{'-', a[x-1], x, 0})
			}
		}
		x, y = prevX, prevY
	}
	out := make([]op, len(rev))
	for i := range rev {
		out[i] = rev[len(rev)-1-i]
	}
	return out
}

func replaceAll(a, b []string) []op {
	var out []op
	for i, s := range a {
		out = append(out, op{'-', s, i + 1, 0})
	}
	for i, s := range b {
		out = append(out, op{'+', s, 0, i + 1})
	}
	return out
}

// hunks groups an edit script into unified-diff hunks with ctx lines of
// context around each change.
func hunks(ops []op, ctx int) []string {
	var out []string
	i := 0
	for i < len(ops) {
		for i < len(ops) && ops[i].kind == ' ' {
			i++
		}
		if i >= len(ops) {
			break
		}
		start := i - ctx
		if start < 0 {
			start = 0
		}
		end := i
		for end < len(ops) {
			if ops[end].kind != ' ' {
				end++
				continue
			}
			run := end
			for run < len(ops) && ops[run].kind == ' ' {
				run++
			}
			if run >= len(ops) || run-end > 2*ctx {
				end = min(end+ctx, len(ops))
				break
			}
			end = run
		}
		out = append(out, hunkText(ops[start:end]))
		i = end
	}
	return out
}

func hunkText(ops []op) string {
	oldStart, newStart, oldCount, newCount := 0, 0, 0, 0
	for _, o := range ops {
		if o.kind != '+' {
			if oldStart == 0 {
				oldStart = o.oldNum
			}
			oldCount++
		}
		if o.kind != '-' {
			if newStart == 0 {
				newStart = o.newNum
			}
			newCount++
		}
	}
	// An empty range names the line before it, 0 at the top: only a text
	// that was empty, or is now, has a hunk without a line of context.
	if oldCount == 0 {
		oldStart = max(newStart-1, 0)
	}
	if newCount == 0 {
		newStart = max(oldStart-1, 0)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "@@ -%s +%s @@\n", rangeOf(oldStart, oldCount), rangeOf(newStart, newCount))
	for _, o := range ops {
		b.WriteByte(o.kind)
		b.WriteString(o.text)
		b.WriteByte('\n')
	}
	return b.String()
}

func rangeOf(start, count int) string {
	if count == 1 {
		return fmt.Sprintf("%d", start)
	}
	return fmt.Sprintf("%d,%d", start, count)
}

// diffStat is how many lines a diff adds and removes.
func diffStat(diff string) (added, removed int) {
	for _, line := range strings.Split(diff, "\n") {
		switch {
		case strings.HasPrefix(line, "+++"), strings.HasPrefix(line, "---"):
		case strings.HasPrefix(line, "+"):
			added++
		case strings.HasPrefix(line, "-"):
			removed++
		}
	}
	return added, removed
}
