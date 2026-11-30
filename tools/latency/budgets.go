package main

import "time"

// budget is a benchmark's name, as go test prints it without the processor
// suffix, and the time its median must stay under.
type budget struct {
	name string
	max  time.Duration
}

// budgets are the budgets docs/architecture/01-map-and-slice.md §9a names:
// physa map index and physa map slice answer in under 50 ms on a generated map
// of 100 capabilities. The benchmarks are in internal/mapindex and
// internal/mapslice. Changing a number here changes the product's promise and
// is the owner's call. The cases are reported in this order.
var budgets = []budget{
	{"BenchmarkIndex", 50 * time.Millisecond},
	{"BenchmarkSlice/three", 50 * time.Millisecond},
	{"BenchmarkSlice/all", 50 * time.Millisecond},
	{"BenchmarkSlice/all_with_all", 50 * time.Millisecond},
	{"BenchmarkSlice/ten_entries", 50 * time.Millisecond},
}

// budgeted reports whether name has a budget.
func budgeted(name string) bool {
	for _, b := range budgets {
		if b.name == name {
			return true
		}
	}
	return false
}
