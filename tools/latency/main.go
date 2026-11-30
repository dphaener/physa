// Command latency reads the output of go test -bench, from a file or from
// standard input, and fails when a budgeted case's median is at or past its
// budget, when a budgeted case has no result, or when a result has no budget.
// The budgets are in budgets.go.
package main

import (
	"bufio"
	"fmt"
	"io"
	"math"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

// run checks the benchmark output named by args (or in stdin) and returns the
// exit code: 0 when every case holds, 1 when one fails, 2 on a usage error.
func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) > 1 {
		fmt.Fprintln(stderr, "latency: usage: latency [FILE]")
		return 2
	}
	in := stdin
	if len(args) == 1 {
		f, err := os.Open(args[0])
		if err != nil {
			fmt.Fprintf(stderr, "latency: cannot read %s: %v\n", args[0], err)
			return 2
		}
		defer f.Close()
		in = f
	}
	samples, err := parse(in)
	if err != nil {
		fmt.Fprintf(stderr, "latency: cannot read input: %v\n", err)
		return 2
	}

	failed := 0
	for _, b := range budgets {
		name, budget := b.name, b.max
		s := samples[name]
		switch {
		case len(s) == 0:
			fmt.Fprintf(stdout, "%s: no result, budget %s\n", name, budget)
			failed++
		case median(s) >= float64(budget):
			fmt.Fprintf(stdout, "%s: median %s of %d runs, over its budget of %s\n", name, shown(median(s)), len(s), budget)
			failed++
		default:
			fmt.Fprintf(stdout, "%s: median %s of %d runs, budget %s\n", name, shown(median(s)), len(s), budget)
		}
	}
	var extra []string
	for name := range samples {
		if !budgeted(name) {
			extra = append(extra, name)
		}
	}
	sort.Strings(extra)
	for _, name := range extra {
		fmt.Fprintf(stdout, "%s: no budget in tools/latency\n", name)
		failed++
	}

	total := len(budgets) + len(extra)
	if failed > 0 {
		fmt.Fprintf(stderr, "latency: %d of %d cases failed\n", failed, total)
		return 1
	}
	fmt.Fprintf(stdout, "latency: ok (%d cases)\n", total)
	return 0
}

// median returns the element at index len/2 of the sorted samples: the upper
// middle on an even count.
func median(s []float64) float64 {
	c := append([]float64(nil), s...)
	sort.Float64s(c)
	return c[len(c)/2]
}

// shown renders nanoseconds as a duration rounded to three significant digits.
func shown(ns float64) string {
	d := time.Duration(ns)
	unit := time.Duration(1)
	for v := d; v >= 1000; v /= 10 {
		unit *= 10
	}
	return d.Round(unit).String()
}

var procSuffix = regexp.MustCompile(`-\d+$`)

// parse reads result lines into ns/op samples per benchmark name. A name that
// is not budgeted as printed loses its processor suffix.
func parse(r io.Reader) (map[string][]float64, error) {
	out := map[string][]float64{}
	sc := bufio.NewScanner(r)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 4 || !strings.HasPrefix(f[0], "Benchmark") {
			continue
		}
		if _, err := strconv.Atoi(f[1]); err != nil {
			continue
		}
		ns, ok := nsPerOp(f[2:])
		if !ok {
			continue
		}
		name := f[0]
		if !budgeted(name) {
			name = procSuffix.ReplaceAllString(name, "")
		}
		out[name] = append(out[name], ns)
	}
	return out, sc.Err()
}

// nsPerOp finds the value whose unit is ns/op in value and unit pairs.
func nsPerOp(pairs []string) (float64, bool) {
	for i := 0; i+1 < len(pairs); i += 2 {
		if pairs[i+1] != "ns/op" {
			continue
		}
		v, err := strconv.ParseFloat(pairs[i], 64)
		if err != nil || math.IsNaN(v) || v < 0 {
			return 0, false
		}
		return v, true
	}
	return 0, false
}
