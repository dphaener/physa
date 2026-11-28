package client

import (
	"strings"

	"example.com/publicapi/internal/inner"
)

// Quiet has an internal type only in an unexported field.
type Quiet struct {
	Name string
	t    inner.T
}

// Count uses an internal type inside its body only.
func (q Quiet) Count() int {
	var t inner.T
	return len(t.Name) + len(q.Name)
}

// peek is an unexported method of an exported type.
func (q Quiet) peek() inner.T { return q.t }

// helper is an unexported function.
func helper(t inner.T) inner.T { return t }

// cache is an unexported variable.
var cache inner.T

// level is an unexported constant.
const level inner.Kind = 2

// unreached is unexported and no exported identifier reaches it.
type unreached struct{ X inner.T }

// Get is exported on an unexported type nothing exported reaches.
func (unreached) Get() inner.T { return inner.T{} }

// Greeting has no declared type, and its value names no internal package.
var Greeting = strings.ToUpper("hi")

// Zero has a declared type of the package's own.
var Zero Quiet

// Pair is generic, and its type parameter shadows nothing internal.
type Pair[K comparable, V any] struct {
	Key K
	Val V
}

// Keys has a constraint from outside internal/.
func Keys[K comparable](m map[K]bool) []K {
	var out []K
	for k := range m {
		out = append(out, k)
	}
	return out
}
