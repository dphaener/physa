// Package inner is a fixture: an internal package whose types the public
// package must not show.
package inner

// T is a struct the public package may use only out of sight.
type T struct{ Name string }

// Kind is a named integer.
type Kind int

// Box holds one value of any type.
type Box[V any] struct{ Val V }

// Iface is an interface the public package may embed.
type Iface interface{ Do() }

// C is a constraint.
type C interface{ ~int | ~string }

// Value is a constant of the package.
const Value = 3

// New makes a T.
func New() T { return T{} }

// Dir names a directory, for a body that uses the package.
func Dir() string { return "dir" }
