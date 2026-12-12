//go:build !windows

package server

import (
	"strings"
	"testing"
	"time"

	"github.com/saschazesiger/SocratesAgent/internal/config"
)

func at(now time.Time, d time.Duration) string { return now.Add(d).UTC().Format(time.RFC3339) }

func TestHeadroomPrefersTheAllowanceThatRenewsFirst(t *testing.T) {
	now := time.Now()
	// 20% of the week left with ten hours to go is used faster than 70% left
	// with six days to go, so it is the one that would go to waste.
	soon := []usageWindow{{Label: "5h", UsedPercent: 0, ResetsAt: at(now, 3*time.Hour)}, {Label: "7d", UsedPercent: 80, ResetsAt: at(now, 10*time.Hour)}}
	late := []usageWindow{{Label: "5h", UsedPercent: 0, ResetsAt: at(now, 3*time.Hour)}, {Label: "7d", UsedPercent: 30, ResetsAt: at(now, 140*time.Hour)}}
	a, _ := headroom(soon, now)
	b, _ := headroom(late, now)
	if a <= b {
		t.Fatalf("headroom(soon) = %v, headroom(late) = %v", a, b)
	}
	// A five-hour window that is nearly used up holds an account back.
	tight := []usageWindow{{Label: "5h", UsedPercent: 95, ResetsAt: at(now, time.Hour)}, {Label: "7d", UsedPercent: 80, ResetsAt: at(now, 10*time.Hour)}}
	if c, _ := headroom(tight, now); c >= b {
		t.Fatalf("headroom(tight) = %v, not below %v", c, b)
	}
	if rate, known := headroom([]usageWindow{{Label: "5h", UsedPercent: 100}, {Label: "7d", UsedPercent: 10}}, now); !known || rate != 0 {
		t.Fatalf("an account at its limit has headroom %v, %v", rate, known)
	}
	if _, known := headroom(nil, now); known {
		t.Fatal("no reading is known")
	}
	// A window whose renewal has passed is empty again.
	renewed := current([]usageWindow{{Label: "5h", UsedPercent: 100, ResetsAt: at(now, -time.Minute)}}, now)
	if renewed[0].UsedPercent != 0 {
		t.Fatalf("a renewed window reads %v", renewed[0].UsedPercent)
	}
}

func TestCurrentNormalizesTheRenewal(t *testing.T) {
	now := time.Date(2026, 9, 5, 8, 0, 0, 0, time.UTC)
	got := current([]usageWindow{
		// Anthropic's shape: microseconds and an offset.
		{Label: "5h", UsedPercent: 40, ResetsAt: "2026-09-05T12:30:00.123456+02:00"},
		{Label: "7d", UsedPercent: 12, ResetsAt: "not a time"},
		{Label: "Fable", UsedPercent: 5},
		{Label: "5h", UsedPercent: 90, ResetsAt: "2026-09-05T07:59:59Z"},
	}, now)
	if got[0].ResetsAt != "2026-09-05T10:30:00Z" || got[0].UsedPercent != 40 {
		t.Fatalf("a future renewal = %#v", got[0])
	}
	if got[1].ResetsAt != "" || got[1].UsedPercent != 12 {
		t.Fatalf("an unreadable renewal = %#v", got[1])
	}
	if got[2].ResetsAt != "" || got[2].UsedPercent != 5 {
		t.Fatalf("no renewal = %#v", got[2])
	}
	if got[3].ResetsAt != "" || got[3].UsedPercent != 0 {
		t.Fatalf("a passed renewal = %#v", got[3])
	}
}

// The accounts are listed in the order to take them: room first, the most
// headroom first; then no reading; then those at a limit, the one that
// renews first first; then those not signed in. The recommendation is the
// first that can be taken.
func TestRankAccounts(t *testing.T) {
	now := time.Now()
	week := func(used float64) []usageWindow {
		return []usageWindow{{Label: "5h", UsedPercent: 0, ResetsAt: at(now, 3*time.Hour)}, {Label: "7d", UsedPercent: used, ResetsAt: at(now, 100*time.Hour)}}
	}
	views := []accountView{
		{ID: "out", Agent: "claude", Automatic: true, Enabled: true, State: "needs_signin", Order: 1},
		{ID: "late", Agent: "claude", Automatic: true, Enabled: true, State: "signed_in", Order: 2, LimitedUntil: now.Add(90 * time.Hour).UnixMilli()},
		{ID: "key", Agent: "claude", Automatic: true, Enabled: true, State: "signed_in", Order: 3},
		{ID: "some", Agent: "claude", Automatic: true, Enabled: true, State: "signed_in", Order: 4, Limits: week(60)},
		{ID: "soon", Agent: "claude", Automatic: true, Enabled: true, State: "signed_in", Order: 5, Limits: []usageWindow{{Label: "5h", UsedPercent: 100, ResetsAt: at(now, time.Hour)}}},
		{ID: "most", Agent: "claude", Automatic: true, Enabled: true, State: "signed_in", Order: 6, Limits: week(10)},
		{ID: "codex", Agent: "codex", Automatic: true, Enabled: true, State: "signed_in", Order: 7},
	}
	var got []string
	for _, v := range rankAccounts(views, "claude", now) {
		got = append(got, v.ID)
	}
	if want := "most some key soon late out"; strings.Join(got, " ") != want {
		t.Fatalf("ranked %v, want %s", got, want)
	}
	if r := recommendAccount(views, "claude", config.PickMostLeft, "", now); r != "most" {
		t.Fatalf("recommended %q", r)
	}
	if r := recommendAccount(views, "claude", config.PickMostLeft, "most", now); r != "some" {
		t.Fatalf("recommended past the excluded one: %q", r)
	}
	if r := recommendAccount(views[:2], "claude", config.PickMostLeft, "", now); r != "" {
		t.Fatalf("an account at its limit was recommended: %q", r)
	}
	// One the person keeps for choosing by hand is never the one.
	views[5].Automatic = false
	if r := recommendAccount(views, "claude", config.PickMostLeft, "", now); r != "some" {
		t.Fatalf("recommended past the one not to use automatically: %q", r)
	}
	views[5].Automatic = true
	// Nor is a disabled one, which no choice offers.
	views[5].Enabled = false
	if r := recommendAccount(views, "claude", config.PickMostLeft, "", now); r != "some" {
		t.Fatalf("recommended a disabled account: %q", r)
	}
	views[5].Enabled = true
	// With Pick at "first" (Antigravity's default) it is the person's first
	// signed-in account, at its limit or not: never another Google account
	// because one ran out.
	agy := []accountView{
		{ID: "out", Agent: "antigravity", Automatic: true, Enabled: true, State: "needs_sign_in", Order: 1},
		{ID: "first", Agent: "antigravity", Automatic: true, Enabled: true, State: "signed_in", Order: 2, LimitedUntil: now.Add(time.Hour).UnixMilli()},
		{ID: "fresh", Agent: "antigravity", Automatic: true, Enabled: true, State: "signed_in", Order: 3, Limits: week(0)},
	}
	if r := recommendAccount(agy, "antigravity", config.PickFirst, "", now); r != "first" {
		t.Fatalf("antigravity recommended %q", r)
	}
	if r := recommendAccount(agy, "antigravity", config.PickFirst, "first", now); r != "fresh" {
		t.Fatalf("antigravity past the excluded one: %q", r)
	}
	agy[1].Automatic = false
	if r := recommendAccount(agy, "antigravity", config.PickFirst, "", now); r != "fresh" {
		t.Fatalf("antigravity past the one not to use automatically: %q", r)
	}
	agy[1].Automatic = true
	agy[1].Enabled = false
	if r := recommendAccount(agy, "antigravity", config.PickFirst, "", now); r != "fresh" {
		t.Fatalf("antigravity recommended a disabled account: %q", r)
	}
	agy[1].Enabled = true
	// Set to "most left", Antigravity picks as every other agent does.
	if r := recommendAccount(agy, "antigravity", config.PickMostLeft, "", now); r != "fresh" {
		t.Fatalf("antigravity at most left recommended %q", r)
	}
	// An account Google wants verified first is never the one.
	agy[1].VerifyURL, agy[2].VerifyURL = "https://accounts.google.com/x", "https://accounts.google.com/y"
	for _, pick := range []string{config.PickFirst, config.PickMostLeft} {
		if r := recommendAccount(agy, "antigravity", pick, "", now); r != "" {
			t.Fatalf("an account to verify was recommended at %s: %q", pick, r)
		}
	}
	agy[1].VerifyURL = ""
	if r := recommendAccount(agy, "antigravity", config.PickFirst, "", now); r != "first" {
		t.Fatalf("the first account not to verify: %q", r)
	}
	agy[1].VerifyURL, agy[2].VerifyURL = "https://accounts.google.com/x", ""
	if r := recommendAccount(agy, "antigravity", config.PickFirst, "", now); r != "fresh" {
		t.Fatalf("past the account to verify: %q", r)
	}
}

// An account nobody has used yet comes before every other, however much
// headroom the others have: 0% in both windows beats 50% of a week that
// renews in a day, whose rate is far higher. Used at all - 1% of the week,
// or the five hours alone - it is ranked by its headroom like the rest.
func TestAnUnusedAccountIsRecommendedFirst(t *testing.T) {
	now := time.Now()
	reading := func(five, week float64, renews time.Duration) []usageWindow {
		return []usageWindow{{Label: "5h", UsedPercent: five, ResetsAt: at(now, 3*time.Hour)}, {Label: "7d", UsedPercent: week, ResetsAt: at(now, renews)}}
	}
	views := []accountView{
		{ID: "half", Agent: "claude", Automatic: true, Enabled: true, State: "signed_in", Order: 1, Limits: reading(0, 50, 24*time.Hour)},
		{ID: "key", Agent: "claude", Automatic: true, Enabled: true, State: "signed_in", Order: 2},
		{ID: "touched", Agent: "claude", Automatic: true, Enabled: true, State: "signed_in", Order: 3, Limits: reading(0, 1, 160*time.Hour)},
		{ID: "fresh", Agent: "claude", Automatic: true, Enabled: true, State: "signed_in", Order: 4, Limits: []usageWindow{{Label: "5h", UsedPercent: 0}, {Label: "7d", UsedPercent: 0.2}}},
		{ID: "burst", Agent: "claude", Automatic: true, Enabled: true, State: "signed_in", Order: 5, Limits: reading(30, 0, 160*time.Hour)},
		{ID: "resting", Agent: "claude", Automatic: true, Enabled: true, State: "signed_in", Order: 6, LimitedUntil: now.Add(time.Hour).UnixMilli(), Limits: reading(0, 0, 160*time.Hour)},
		{ID: "gone", Agent: "claude", Automatic: true, Enabled: true, State: "needs_signin", Order: 7, Limits: reading(0, 0, 160*time.Hour)},
	}
	var got []string
	for _, v := range rankAccounts(views, "claude", now) {
		got = append(got, v.ID)
	}
	if want := "fresh half touched burst key resting gone"; strings.Join(got, " ") != want {
		t.Fatalf("ranked %v, want %s", got, want)
	}
	if r := recommendAccount(views, "claude", config.PickMostLeft, "", now); r != "fresh" {
		t.Fatalf("recommended %q", r)
	}
	if r := recommendAccount(views, "claude", config.PickMostLeft, "fresh", now); r != "half" {
		t.Fatalf("recommended past the unused one: %q", r)
	}
	// Two unused: the one whose week renews first, whose allowance would
	// go to waste first.
	two := []accountView{
		{ID: "long", Agent: "claude", Automatic: true, Enabled: true, State: "signed_in", Order: 1, Limits: reading(0, 0, 150*time.Hour)},
		{ID: "short", Agent: "claude", Automatic: true, Enabled: true, State: "signed_in", Order: 2, Limits: reading(0, 0, 20*time.Hour)},
	}
	if r := recommendAccount(two, "claude", config.PickMostLeft, "", now); r != "short" {
		t.Fatalf("of two unused, recommended %q", r)
	}
}
