package bound

import (
	"slices"
	"strings"
)

// Fill returns line with every {change} replaced by change, as the Change:
// trailer names it (<pursuit>/<change>), and every {run} by run, the run's
// number. A value made only of letters, digits, '_', '.', '/' and '-' goes in
// as written, so a placeholder inside a quoted argument still works; any other
// value is single-quoted, each ' in it written as quote, backslash, quote,
// quote. Pursuit slugs and change names are slugs today, so the quoting is a
// defence.
func Fill(line, change, run string) string {
	return strings.NewReplacer("{change}", quote(change), "{run}", quote(run)).Replace(line)
}

// quote returns v as one shell word that keeps its text.
func quote(v string) string {
	if v != "" && strings.IndexFunc(v, func(r rune) bool { return !safe(r) }) < 0 {
		return v
	}
	return "'" + strings.ReplaceAll(v, "'", `'\''`) + "'"
}

// safe reports whether r may stand in a shell word without quoting.
func safe(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' ||
		r == '_' || r == '.' || r == '/' || r == '-'
}

// agentSession names the variables that mark, or belong to, the agent session
// the engine may have been started from. An interactive agent must start in
// the pty as its own session, so none of them reaches it. The Claude Code
// marker names are written here: internal/adapter/claude knows only two of
// them, and in a function that does not export them.
var agentSession = []string{
	"CLAUDECODE", "CLAUDE_CODE_SESSION_ID", "CLAUDE_CODE_ENTRYPOINT",
	"CLAUDE_CODE_CHILD_SESSION", "CLAUDE_CODE_CHILD_NOTES_DIR",
	"CLAUDE_CODE_MESSAGING_SOCKET", "CLAUDE_CODE_MESSAGING_TOKEN",
	"CLAUDE_CODE_SESSION_ATTENDED", "CLAUDE_PID",
}

// terminal names the variables that describe the terminal the engine was
// started in, not the engine's pty, and the ones the engine sets itself.
var terminal = []string{"TERM_PROGRAM", "TERM_PROGRAM_VERSION", "TERM", "PHYSA_RUN", "PHYSA_CHANGE", "PHYSA_SPEC"}

// Environ returns a new environment for a run's commands: base without the
// agent session's variables, the terminal's and any earlier PHYSA_RUN,
// PHYSA_CHANGE or PHYSA_SPEC, then TERM=xterm-256color and the run, change
// and spec file added. Every other variable is kept as it is.
func Environ(base []string, run, change, spec string) []string {
	out := make([]string, 0, len(base)+4)
	for _, kv := range base {
		name, _, _ := strings.Cut(kv, "=")
		if slices.Contains(agentSession, name) || slices.Contains(terminal, name) {
			continue
		}
		out = append(out, kv)
	}
	return append(out, "TERM=xterm-256color", "PHYSA_RUN="+run, "PHYSA_CHANGE="+change, "PHYSA_SPEC="+spec)
}
