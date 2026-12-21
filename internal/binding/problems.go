package binding

import (
	"fmt"
	"strconv"
	"strings"
)

// Kind is what is wrong with a binding.
type Kind int

// The kinds of Problem.
const (
	// NotTOML is a file that is not TOML.
	NotTOML Kind = iota + 1
	// WrongType is a key whose value is not what the binding needs there: a
	// table for run and report, a string for a command.
	WrongType
	// Unknown is a key the binding does not have.
	Unknown
	// Missing is a required command that is absent, empty or blank.
	Missing
	// BadDuration is a stall that is a string but not a time above zero.
	BadDuration
)

// Error is a binding that was read but is not valid. Problems are in file
// order, with missing keys last.
type Error struct {
	Problems []Problem
}

// Error says every problem, one after another.
func (e *Error) Error() string {
	if len(e.Problems) == 0 {
		return "the harness binding is not valid"
	}
	parts := make([]string, len(e.Problems))
	for i, p := range e.Problems {
		parts[i] = p.String()
	}
	return strings.Join(parts, "; ")
}

// Problem is one thing wrong with a binding.
type Problem struct {
	// Kind is what is wrong.
	Kind Kind
	// Key is the key, dotted and spelled as written: "run.result", "reprt",
	// "run.Start". A part TOML would
	// quote is quoted. It is empty for a file that is not TOML.
	Key string
	// Line is the key's line in the file, from 1, or 0 where there is none,
	// as for a missing key.
	Line int
	// Detail is, for a file that is not TOML, the TOML library's message; for
	// a wrong type, what the key must be ("a string" or "a table"); for a
	// bad duration, what is wrong with the time and how to write it.
	Detail string

	// column puts problems on one line in order.
	column int
}

// String says the problem for a person, naming its key and its line.
func (p Problem) String() string {
	var s string
	switch p.Kind {
	case NotTOML:
		s = "not TOML (" + p.Detail + ")"
	case WrongType:
		s = p.Key + " must be " + p.Detail
	case Unknown:
		s = "unknown key " + p.Key
	case Missing:
		s = "missing key " + p.Key
	case BadDuration:
		s = p.Key + ": " + p.Detail
	default:
		s = "problem with key " + p.Key
	}
	if p.Line > 0 {
		return fmt.Sprintf("line %d: %s", p.Line, s)
	}
	return s
}

// dotted joins the parts of a key as TOML writes them, so a part that is not a
// bare key is quoted: the one key "run.start" is not run's start.
func dotted(key []string) string {
	parts := make([]string, len(key))
	for i, k := range key {
		parts[i] = k
		if k == "" || strings.ContainsFunc(k, func(r rune) bool { return !strings.ContainsRune(bare, r) }) {
			parts[i] = strconv.Quote(k)
		}
	}
	return strings.Join(parts, ".")
}

// bare holds the characters a key may have without quotes.
const bare = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-"
