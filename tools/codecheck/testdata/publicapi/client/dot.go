package client

import (
	. "example.com/publicapi/internal/inner"
	in "example.com/publicapi/internal/inner"
)

// Renamed shows an internal type through a renamed import.
type Renamed struct{ V in.T }

// Dotted uses the dot import in a body only; the import itself is reported.
func Dotted() string { return Dir() }
