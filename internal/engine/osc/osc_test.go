package osc

import (
	"reflect"
	"strings"
	"testing"
)

const (
	esc = "\x1b"
	bel = "\x07"
	st  = "\x1b\\"
)

type feedCase struct {
	name    string
	in      string
	reports []Report
	answers string
}

func report(state, app string, fields map[string]string) Report {
	if fields == nil {
		fields = map[string]string{}
	}
	return Report{State: state, App: app, Fields: fields}
}

func feedCases() []feedCase {
	long := esc + "]7501;state=working:app=claude-code:msg=" + strings.Repeat("A", 5000)
	return []feedCase{
		{name: "working", in: esc + "]7501;state=working:app=claude-code" + st,
			reports: []Report{report("working", "claude-code", nil)}},
		{name: "blocked permission", in: esc + "]7501;state=blocked:app=claude-code:kind=permission:msg=YXBwcm92ZQ==" + st,
			reports: []Report{report("blocked", "claude-code", map[string]string{"kind": "permission", "msg": "YXBwcm92ZQ=="})}},
		{name: "done", in: esc + "]7501;state=done:app=claude-code" + st,
			reports: []Report{report("done", "claude-code", nil)}},
		{name: "bel terminator", in: esc + "]7501;state=working:app=x" + bel,
			reports: []Report{report("working", "x", nil)}},
		{name: "between text and colours", in: "hello \x1b[31mred\x1b[0m" + esc + "]7501;state=done:app=a" + bel + "\x1b[1mbold\x1b[0m tail",
			reports: []Report{report("done", "a", nil)}},
		{name: "two reports", in: esc + "]7501;state=working:app=a" + bel + esc + "]7501;state=blocked:app=a" + st,
			reports: []Report{report("working", "a", nil), report("blocked", "a", nil)}},
		{name: "clear dropped", in: esc + "]7501;state=clear" + st},
		{name: "clear with app dropped", in: esc + "]7501;state=clear:app=claude-code" + st},
		{name: "id dropped", in: esc + "]7501;state=working:app=a:id=7" + st},
		{name: "no state dropped", in: esc + "]7501;app=a:kind=x" + st},
		{name: "unknown state dropped", in: esc + "]7501;state=idle:app=a" + st},
		{name: "unknown keys kept", in: esc + "]7501;state=working:app=a:progress=40:title=dGl0bGU=:zzz=1" + st,
			reports: []Report{report("working", "a", map[string]string{"progress": "40", "title": "dGl0bGU=", "zzz": "1"})}},
		{name: "other osc code", in: esc + "]0;title" + bel},
		{name: "osc 75010 dropped", in: esc + "]75010;state=working:app=a" + st},
		{name: "query with ST", in: esc + "]7501;?" + st, answers: esc + "]7501;?" + st},
		{name: "query with BEL", in: esc + "]7501;?" + bel, answers: esc + "]7501;?" + st},
		{name: "primary attributes", in: esc + "[c", answers: esc + "[?62;22c"},
		{name: "primary attributes zero", in: esc + "[0c", answers: esc + "[?62;22c"},
		{name: "secondary attributes not answered", in: esc + "[>c"},
		{name: "cursor position not answered", in: esc + "[6n"},
		{name: "attributes with other param not answered", in: esc + "[1c"},
		{name: "over-long osc then report", in: long + esc + "]7501;state=done:app=a" + st,
			reports: []Report{report("done", "a", nil)}},
		{name: "over-long terminated osc then report", in: long + bel + esc + "]7501;state=done:app=a" + st,
			reports: []Report{report("done", "a", nil)}},
		{name: "esc in osc aborts and restarts", in: esc + "]7501;state=working" + esc + "]7501;state=done:app=a" + bel,
			reports: []Report{report("done", "a", nil)}},
		{name: "esc in osc then csi", in: esc + "]7501;state=working" + esc + "[c",
			answers: esc + "[?62;22c"},
		{name: "query and report and attributes", in: esc + "]7501;?" + bel + esc + "[c" + esc + "]7501;state=working:app=a" + bel,
			reports: []Report{report("working", "a", nil)},
			answers: esc + "]7501;?" + st + esc + "[?62;22c"},
		{name: "lone esc at end", in: "text" + esc},
		{name: "plain text", in: "nothing to see\r\n"},
	}
}

func equalResult(t *testing.T, label string, gotR []Report, gotA []byte, c feedCase) {
	t.Helper()
	if len(gotR) != len(c.reports) || (len(gotR) > 0 && !reflect.DeepEqual(gotR, c.reports)) {
		t.Errorf("%s: reports = %+v, want %+v", label, gotR, c.reports)
	}
	if string(gotA) != c.answers {
		t.Errorf("%s: answers = %q, want %q", label, gotA, c.answers)
	}
}

func TestFeedWhole(t *testing.T) {
	for _, c := range feedCases() {
		t.Run(c.name, func(t *testing.T) {
			var r Reader
			gotR, gotA := r.Feed([]byte(c.in))
			equalResult(t, "whole", gotR, gotA, c)
		})
	}
}

func TestFeedSplitAtEveryOffset(t *testing.T) {
	for _, c := range feedCases() {
		t.Run(c.name, func(t *testing.T) {
			for i := 0; i <= len(c.in); i++ {
				var r Reader
				var gotR []Report
				var gotA []byte
				for _, part := range []string{c.in[:i], c.in[i:]} {
					rs, as := r.Feed([]byte(part))
					gotR = append(gotR, rs...)
					gotA = append(gotA, as...)
				}
				equalResult(t, "split at "+string(rune('0'+i%10)), gotR, gotA, c)
				if t.Failed() {
					t.Fatalf("failed at offset %d", i)
				}
			}
		})
	}
}

func TestFeedOneByteAtATime(t *testing.T) {
	for _, c := range feedCases() {
		t.Run(c.name, func(t *testing.T) {
			var r Reader
			var gotR []Report
			var gotA []byte
			for i := 0; i < len(c.in); i++ {
				rs, as := r.Feed([]byte{c.in[i]})
				gotR = append(gotR, rs...)
				gotA = append(gotA, as...)
			}
			equalResult(t, "bytewise", gotR, gotA, c)
		})
	}
}

func TestFeedKeepsStateBetweenInputs(t *testing.T) {
	var r Reader
	rs, as := r.Feed([]byte("text" + esc))
	if len(rs) != 0 || len(as) != 0 {
		t.Fatalf("lone esc gave %+v %q", rs, as)
	}
	rs, as = r.Feed([]byte("[c"))
	if len(rs) != 0 || string(as) != esc+"[?62;22c" {
		t.Fatalf("continuation gave %+v %q", rs, as)
	}
}
