// Package osc reads OSC 7501 state reports from a terminal's output and says
// what the engine's terminal answers to the queries an agent's program sends.
// It does no I/O: a Reader is fed bytes and returns what it found.
package osc

import "strings"

const (
	maxOSC = 4096
	maxCSI = 32
)

// Report is one state report a program wrote to its terminal. Fields holds
// every other key of the report, unknown ones included.
type Report struct {
	State, App string
	Fields     map[string]string
}

type mode int

const (
	ground mode = iota
	afterEsc
	inCSI
	inOSC
	inOSCEsc
)

// Reader reads reports from a stream however it is split between Feeds. The
// zero value is ready to use.
type Reader struct {
	mode    mode
	buf     []byte
	discard bool
}

// Feed reads p and returns the reports the engine acts on (state working,
// blocked or done, with no id key) and the bytes the terminal answers: for the
// 7501 query and for a primary device attributes query. Nothing else is
// reported or answered.
func (r *Reader) Feed(p []byte) (reports []Report, answers []byte) {
	for _, b := range p {
		r.step(b, &reports, &answers)
	}
	return reports, answers
}

func (r *Reader) step(b byte, reports *[]Report, answers *[]byte) {
	switch r.mode {
	case ground:
		if b == 0x1b {
			r.mode = afterEsc
		}
	case afterEsc:
		switch b {
		case '[':
			r.mode, r.buf = inCSI, r.buf[:0]
		case ']':
			r.mode, r.buf, r.discard = inOSC, r.buf[:0], false
		case 0x1b:
		default:
			r.mode = ground
		}
	case inCSI:
		r.stepCSI(b, answers)
	case inOSC:
		switch {
		case b == 0x07:
			r.finishOSC(reports, answers)
		case b == 0x1b:
			r.mode = inOSCEsc
		case len(r.buf) >= maxOSC:
			r.discard = true
			r.buf = r.buf[:0]
		case !r.discard:
			r.buf = append(r.buf, b)
		}
	case inOSCEsc:
		if b == '\\' {
			r.finishOSC(reports, answers)
			return
		}
		r.mode = afterEsc
		r.step(b, reports, answers)
	}
}

func (r *Reader) stepCSI(b byte, answers *[]byte) {
	switch {
	case b == 0x1b:
		r.mode = afterEsc
	case b >= 0x40 && b <= 0x7e:
		params := string(r.buf)
		if b == 'c' && (params == "" || params == "0") {
			*answers = append(*answers, "\x1b[?62;22c"...)
		}
		r.mode = ground
	case b >= 0x20 && b <= 0x3f && len(r.buf) < maxCSI:
		r.buf = append(r.buf, b)
	default:
		r.mode = ground
	}
}

func (r *Reader) finishOSC(reports *[]Report, answers *[]byte) {
	r.mode = ground
	data, dropped := string(r.buf), r.discard
	r.buf, r.discard = r.buf[:0], false
	if dropped {
		return
	}
	rest, ok := strings.CutPrefix(data, "7501;")
	if !ok {
		return
	}
	if rest == "?" {
		*answers = append(*answers, "\x1b]7501;?\x1b\\"...)
		return
	}
	if rep, ok := parse(rest); ok {
		*reports = append(*reports, rep)
	}
}

func parse(data string) (Report, bool) {
	rep := Report{Fields: map[string]string{}}
	for _, part := range strings.Split(data, ":") {
		key, value, _ := strings.Cut(part, "=")
		switch key {
		case "state":
			rep.State = value
		case "app":
			rep.App = value
		default:
			rep.Fields[key] = value
		}
	}
	if _, named := rep.Fields["id"]; named {
		return Report{}, false
	}
	switch rep.State {
	case "working", "blocked", "done":
		return rep, true
	}
	return Report{}, false
}
