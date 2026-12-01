//go:build !windows

package claude

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/saschazesiger/SocratesAgent/internal/agent"
)

// Short replies on the real claude: the same small task with the setting off
// and on, the text the agent writes and its output tokens compared. The
// Concise style must say less and still end the turn with what was done.
// SOCRATES_CLAUDE_LIVE_MODEL picks the model (haiku by default),
// SOCRATES_CLAUDE_LIVE_LONG=1 a task of several steps.
func TestLiveShortReplies(t *testing.T) {
	task := "Create calc.py with functions add, sub, mul and div (div raises ValueError on zero), and " +
		"test_calc.py with a unittest for each. Run `python3 -m unittest -q` once, then tell me how it went."
	files := map[string]string{}
	if os.Getenv("SOCRATES_CLAUDE_LIVE_LONG") == "1" {
		// A task of several steps, where the default style narrates.
		task = "The tests in this folder fail. Find out why, fix the code (not the tests), run the tests " +
			"again, and tell me what was wrong."
		files["inventory.py"] = "def total(items):\n    return sum(i['price'] for i in items)\n\n" +
			"def restock(stock, name, n):\n    stock[name] = stock.get(name, 0) - n\n    return stock\n\n" +
			"def cheapest(items):\n    return max(items, key=lambda i: i['price'])['name']\n"
		files["test_inventory.py"] = "import unittest\nfrom inventory import total, restock, cheapest\n\n" +
			"class T(unittest.TestCase):\n" +
			"    def test_total(self):\n        self.assertEqual(total([{'price': 2, 'qty': 3}]), 6)\n" +
			"    def test_restock(self):\n        self.assertEqual(restock({}, 'a', 2), {'a': 2})\n" +
			"    def test_cheapest(self):\n        self.assertEqual(cheapest([{'name': 'a', 'price': 1}, {'name': 'b', 'price': 2}]), 'a')\n"
	}
	run := func(concise bool) (text string, out int64, cost float64) {
		e := liveEnv(t)
		for name, body := range files {
			if err := os.WriteFile(e.work+"/"+name, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		a, r := New(Options{}), newRec()
		spec := e.spec("")
		spec.Effort, spec.Concise = "", concise
		if m := os.Getenv("SOCRATES_CLAUDE_LIVE_MODEL"); m != "" {
			spec.Model = m
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := a.Start(ctx, spec, r); err != nil {
			t.Fatalf("start: %v", err)
		}
		defer func() { _ = a.Stop() }()
		send(t, a, "m1", task)
		for _, ev := range liveWait(t, r, 1, 5*time.Minute) {
			if ev.Type == agent.TypeTurnEnded {
				cost = ev.CostUSD
				if ev.Usage != nil {
					out = ev.Usage.Output
				}
			}
		}
		r.view(func(p *agent.Projection) {
			var b strings.Builder
			for _, m := range p.Messages {
				if m.Role != agent.RoleAssistant {
					continue
				}
				for _, part := range partsOf(m, agent.PartText) {
					b.WriteString(part.Text + "\n---\n")
				}
			}
			text = b.String()
		})
		return text, out, cost
	}
	full, fullOut, fullCost := run(false)
	short, shortOut, shortCost := run(true)
	t.Logf("default: %d characters, %d output tokens, $%.4f\n%s", len(full), fullOut, fullCost, full)
	t.Logf("concise: %d characters, %d output tokens, $%.4f\n%s", len(short), shortOut, shortCost, short)
	if strings.TrimSpace(short) == "" {
		t.Fatal("the concise turn said nothing")
	}
	if len(short) >= len(full) {
		t.Errorf("the concise turn wrote %d characters, the default %d", len(short), len(full))
	}
}
