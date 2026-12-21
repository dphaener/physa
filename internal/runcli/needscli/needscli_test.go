package needscli

import (
	"bytes"
	"context"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dphaener/physa/client"
	"github.com/dphaener/physa/internal/command"
	"github.com/dphaener/physa/internal/enginestart"
	"github.com/dphaener/physa/internal/forge"
	"github.com/dphaener/physa/internal/ideacli"
	"github.com/dphaener/physa/internal/proc"
)

// plain is an Env that prints plain text and never starts an engine: a
// command that tries fails the test.
func plain(t *testing.T, dir string) *ideacli.Env {
	return &ideacli.Env{
		Proc: proc.State{Dir: dir, Wd: dir, Env: []string{"XDG_CONFIG_HOME=" + filepath.Join(dir, "config")}},
		Start: enginestart.Options{Command: func(dir string, _ time.Duration) *exec.Cmd {
			t.Errorf("a command tried to start an engine on %s", dir)
			return exec.Command("false")
		}},
		IsInteractive: func() bool { return false },
		Person:        func(string, forge.Forge, io.Writer) string { return "cy" },
	}
}

// render is what show prints for items, as plain text.
func render(t *testing.T, items []client.NeedsYouItem) string {
	var b bytes.Buffer
	show(plain(t, t.TempDir()).View(&b), items)
	return b.String()
}

func TestShowNothing(t *testing.T) {
	if got := render(t, []client.NeedsYouItem{}); got != "Nothing needs you.\n" {
		t.Errorf("an empty list printed %q", got)
	}
}

// TestShowAnAskAndACall prints an ask with its number and the line that
// answers it, and a call with who made it, each its own block, with a
// harness's text kept on its one line.
func TestShowAnAskAndACall(t *testing.T) {
	got := render(t, []client.NeedsYouItem{
		{Kind: "ask", Person: "ann", Pursuit: "try-a-quiet-mode", Change: "quiet-flag", Run: 1, Ask: 3,
			Text: "Hide warnings?\nStill lacks", HowTo: "physa run answer 3 <text>", At: "2026-11-22T10:10:00Z"},
		{Kind: "call", Person: "ann", Pursuit: "try-a-quiet-mode", Change: "quiet-flag", Run: 1,
			Text: "hide them: the flag says quiet", MadeBy: "the harness of run 1, on behalf of ann", At: "2026-11-22T10:05:00Z"},
	})
	want := `An ask
waits on     ann
pursuit      try-a-quiet-mode
change       quiet-flag
run          1
ask          3
text         Hide warnings?\nStill lacks
raised       2026-11-22 10:10 UTC
answer with  physa run answer 3 <text>

A call
on behalf of  ann
pursuit       try-a-quiet-mode
change        quiet-flag
run           1
made by       the harness of run 1, on behalf of ann
text          hide them: the flag says quiet
raised        2026-11-22 10:05 UTC
`
	if got != want {
		t.Errorf("printed\n%s\nwant\n%s", got, want)
	}
}

// TestShowEveryKind titles each kind of item, leaves out what an item does
// not name, and names how to stop a stalled run.
func TestShowEveryKind(t *testing.T) {
	at := "2026-11-22T10:00:00Z"
	got := render(t, []client.NeedsYouItem{
		{Kind: "stall", Person: "ann", Pursuit: "p", Change: "c", Run: 2, Text: "no progress", HowTo: "physa run stop 2", At: at},
		{Kind: "error", Person: "ann", Pursuit: "p", Change: "c", Run: 3, Text: "ended in error", At: at},
		{Kind: "abandoned", Person: "ann", Pursuit: "p", Change: "c", Run: 4, Text: "closed", At: at},
		{Kind: "appetite", Person: "ann", Pursuit: "p", Text: "half spent", At: at},
		{Kind: "breaker", Person: "ann", Pursuit: "p", Text: "tripped", At: at},
	})
	wantIn := []string{
		"A stalled run\n", "stop it with  physa run stop 2\n",
		"A run ended in error\n", "A change abandoned at a closed PR\n",
		"An appetite notice\nwaits on  ann\npursuit   p\ntext      half spent\nraised    2026-11-22 10:00 UTC\n",
		"A circuit breaker\n",
	}
	for _, w := range wantIn {
		if !strings.Contains(got, w) {
			t.Errorf("printed\n%s\nlacks %q", got, w)
		}
	}
	if strings.Count(got, "\n\n") != 4 {
		t.Errorf("want five blocks, got\n%s", got)
	}
}

// TestBadUsageStartsNoEngine gives needs-you an argument: it prints the help,
// exits 2 and reaches no engine.
func TestBadUsageStartsNoEngine(t *testing.T) {
	e := plain(t, t.TempDir())
	var out, errb bytes.Buffer
	root := command.New("physa", "", nil, nil, Command(e))
	code := command.Execute(context.Background(), root, []string{"needs-you", "extra"}, &out, &errb)
	if code != 2 || out.Len() != 0 || !strings.Contains(errb.String(), "usage: "+usage) {
		t.Errorf("code %d, stdout %q, stderr %q; want 2 and the help", code, out.String(), errb.String())
	}
}

// TestUsageNamesEveryFlag ties the usage line to the flags.
func TestUsageNamesEveryFlag(t *testing.T) {
	root := command.New("physa", "", nil, nil, Command(&ideacli.Env{}))
	if problems := command.Drift(root); len(problems) > 0 {
		t.Errorf("usage drift:\n%s", strings.Join(problems, "\n"))
	}
}
