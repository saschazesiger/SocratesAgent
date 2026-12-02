// Package antigravity drives Google's Antigravity CLI (agy) for a chat, over
// the Agent Client Protocol it serves on stdio (`agy acp`). It is the
// fifth adapter of the agent host (AGENT-HOST.md §5.4); the launch policy is
// HARNESS-POLICY.md's "Antigravity", what was verified against the CLI
// research/10-antigravity.md.
package antigravity

// Harness is the name the adapter is registered under.
const Harness = "antigravity"

// Version is what the adapter tells agy it is (clientInfo); main sets it to
// Socrates' version.
var Version = "dev"

// The adapter itself runs on Linux and macOS only (process groups,
// signals), as Codex's and OpenCode's do; what the accounts use of this
// package (the folder, the environment, the sign-in's arguments) builds
// everywhere.
