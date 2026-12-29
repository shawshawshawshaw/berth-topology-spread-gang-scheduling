package tests

import (
	"os"
	"strings"
	"testing"

	"berth"
)

func run(t *testing.T, script string) string {
	t.Helper()
	var out strings.Builder
	must(t, berth.RunScript(strings.NewReader(script), &out))
	return out.String()
}

func TestScriptPrintsEventsAndState(t *testing.T) {
	got := run(t, `
		# a comment
		node a cpu=2 mem=4 label=host:a
		pod p cpu=2 mem=1 label=app:web grace=1
		settle
		delete p
		show
		advance 1
		show
		settle
	`)
	want := `Bound p a
time 0
node a free cpu=0 mem=3
pod p Terminating on a
time 1
node a free cpu=2 mem=4
nothing to do
`
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestScriptReadsAllOptions(t *testing.T) {
	got := run(t, `
		node a cpu=4 mem=4 label=host:a label=disk:ssd taint=gpu
		pod p label=app:db select=disk:ssd tolerate=gpu prio=2
		pod q label=app:web affinity=host,app:db anti=host,app:x+tier:y tolerate=gpu
		settle
		update a cpu=4 mem=4 cordon
		pod r
		settle
		remove a
		show
	`)
	want := "Bound p a\nBound q a\nnothing to do\ntime 0\npod r Pending\n"
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestScriptGoesOnAfterARefusedCommand(t *testing.T) {
	got := run(t, "delete nothing\nnode a\nnode a\nshow\n")
	want := "line 1: berth: not found\nline 3: berth: name already in use\n" +
		"time 0\nnode a free cpu=0 mem=0\n"
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestScriptStopsAtABadLine(t *testing.T) {
	for _, line := range []string{
		"frobnicate x", "node", "node a cpu=two", "pod p label=app", "pod p colour=red",
		"pod p anti=host", "settle now", "advance soon", "delete a b",
	} {
		var out strings.Builder
		err := berth.RunScript(strings.NewReader("show\n"+line+"\nshow\n"), &out)
		if err == nil || !strings.HasPrefix(err.Error(), "line 2: ") {
			t.Errorf("%q: got error %v, want one for line 2", line, err)
		}
		if out.String() != "time 0\n" {
			t.Errorf("%q: got output %q", line, out.String())
		}
	}
}

func TestExampleScripts(t *testing.T) {
	for name, wantLast := range map[string]string{
		"basic":   "pod cache-1 Running on node-a",
		"preempt": "pod urgent Running on node-b",
	} {
		script, err := os.ReadFile("../examples/" + name + ".script")
		must(t, err)
		out := strings.TrimSpace(run(t, string(script)))
		if !strings.HasSuffix(out, wantLast) {
			t.Errorf("%s: output does not end in %q:\n%s", name, wantLast, out)
		}
	}
}
