package antigravity

import (
	"regexp"
	"strings"
)

// Google may refuse a Google account Antigravity until its owner verifies it
// at Google: its backend answers 403 PERMISSION_DENIED, reason
// VALIDATION_REQUIRED, "Your current account is not eligible for
// Antigravity. Verify your account to continue." (agy 1.5.x). It happens to
// an account that signed in anew from an address Google does not know, such
// as a server's. agy says it in a turn's error; `agy usage` says it and
// prints the page to do it on:
//
//	Error: Eligibility check failed: Your current account is not eligible
//	for Antigravity. Verify your account to continue.
//	...
//	Please verify your account in your browser to continue:
//	https://accounts.google.com/v3/signin/continue?plt=...
//
// Socrates shows that page at the account (Admin → Accounts) and under the
// failed turn; the account works again once it is verified there.

// VerifyFailure is what a chat's turn that Google refused this way says.
// It keeps Google's words "Verify your account", which the server's retry
// takes for a failure that does not go away by itself.
const VerifyFailure = "Google asks to verify this Google account before Antigravity may use it (Verify your account). " +
	"Admin → Accounts has the link: Verify at Google."

// VerifyFallback is the page to send the person to when agy named none.
const VerifyFallback = "https://myaccount.google.com/"

// IsVerifyError says whether an error or agy's output is Google asking for
// the account to be verified.
func IsVerifyError(msg string) bool {
	low := strings.ToLower(msg)
	return strings.Contains(low, "verify your account") || strings.Contains(low, "validation_required")
}

// verifyLink is the page agy prints for it.
var verifyLink = regexp.MustCompile(`https://accounts\.google\.com/[^\s"'<>]+`)

// VerifyURL is the page agy's output names to verify the account on, the
// last one when it names several; "" when it names none.
func VerifyURL(out string) string {
	m := verifyLink.FindAllString(out, -1)
	if len(m) == 0 {
		return ""
	}
	return m[len(m)-1]
}
