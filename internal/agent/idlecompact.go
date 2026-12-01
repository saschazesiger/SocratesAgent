package agent

import "time"

// Idle compaction (HARNESS-POLICY.md, "Compaction"): Claude Code's prompt
// cache lives an hour after a request. A conversation that goes on after a
// longer pause has its whole context written to the cache anew, at twice the
// price of input, and read again by every request after. Claude Code compacts
// such a conversation by itself when it sat idle in a terminal, but a chat's
// CLI is parked long before the hour is up, so it never sees the pause.
// The adapter does it instead: the first message after the pause goes behind
// a /compact.

// DefaultIdleCompactAfter is how long without a request makes a
// conversation idle: the prompt cache's lifetime on a subscription.
const DefaultIdleCompactAfter = time.Hour

// IdleCompact is when to compact a conversation before a message.
type IdleCompact struct {
	// At is the context, in tokens, from which an idle conversation is
	// compacted; 0 is never.
	At int64
	// After is how long without a request makes it idle (0 is
	// DefaultIdleCompactAfter).
	After time.Duration
	// Last is when the conversation last ran a turn, and Context the context
	// in use then, as the journal says (zero when it does not).
	Last    time.Time
	Context int64
}

// Due is whether a message sent at now should go behind a /compact, for a
// conversation whose last request was at last with context tokens in use.
func (c IdleCompact) Due(now, last time.Time, context int64) bool {
	after := c.After
	if after <= 0 {
		after = DefaultIdleCompactAfter
	}
	return c.At > 0 && context >= c.At && !last.IsZero() && now.Sub(last) >= after
}
