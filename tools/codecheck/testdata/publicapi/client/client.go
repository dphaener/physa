// Package client is a fixture: a public package whose exported API shows
// internal types in every way the rule public-surface reports.
package client

import (
	"example.com/publicapi/internal/inner"
	"example.com/publicapi/internal/oddname"
)

// PlanOut shows an internal type as a field, as the real client did.
type PlanOut struct {
	Changes []inner.T
	Name    string
	hidden  inner.T
}

// First is an exported method whose result is internal.
func (p PlanOut) First() inner.T { return p.hidden }

// Deep shows an internal type at every depth of a type expression.
type Deep struct {
	Ptr     *inner.T
	Arr     [2]inner.T
	Map     map[string]inner.T
	Keyed   map[inner.Kind]string
	Ch      chan inner.T
	Fn      func(inner.T) error
	Boxed   inner.Box[int]
	Wrapped Holder[inner.T]
	Nested  struct{ In inner.T }
}

// Holder is generic; its own type parameter is not internal.
type Holder[V any] struct{ Val V }

// Get returns the held value: nothing internal.
func (h Holder[V]) Get() V { return h.Val }

// Constrained has an internal constraint.
type Constrained[V inner.C] struct{ Val V }

// Pick has an internal constraint.
func Pick[V inner.C](v V) V { return v }

// Embeds embeds an internal type.
type Embeds struct{ inner.T }

// Defined is declared as an internal type.
type Defined inner.T

// Alias is an alias of an internal type.
type Alias = inner.T

// List is built from an internal type.
type List []inner.T

// Source has methods that take and give internal types.
type Source interface {
	Next() inner.T
	Put(inner.T)
	Len() int
}

// Wider embeds an internal interface.
type Wider interface{ inner.Iface }

// Make takes an internal type.
func Make(k inner.Kind) error { return nil }

// Load gives an internal type.
func Load() (*inner.T, error) { return nil, nil }

// Default has an internal declared type.
var Default inner.T

// Start has an internal declared type.
const Start inner.Kind = 1

// Low and High: High repeats Low's internal type.
const (
	Low inner.Kind = iota
	High
)

// Made has no declared type and its value names an internal package.
var Made = inner.New()

// Copied has no declared type and its value names an internal package.
const Copied = inner.Value

// Wrapper reaches an internal type through an unexported struct.
type Wrapper struct{ Hidden hidden }

// hidden is unexported, but Wrapper shows its exported field.
type hidden struct {
	X inner.T
	y inner.T
}

// Get is promoted wherever hidden is embedded.
func (hidden) Get() inner.Kind { return 0 }

func (hidden) get() inner.T { return inner.T{} }

// Promotes embeds hidden, promoting its field and its method.
type Promotes struct{ hidden }

// Open returns the unexported type.
func Open() hidden { return hidden{} }

// hiddenList is an unexported alias built from an internal type.
type hiddenList = []inner.T

// All returns the unexported alias.
func All() hiddenList { return nil }

// node refers to itself; following it must end.
type node struct {
	Next *node
	Val  inner.T
}

// Tree reaches node.
type Tree struct{ Root *node }

// Odd shows a type from a package whose name is not its path's last element.
type Odd struct{ Thing odd.Thing }
