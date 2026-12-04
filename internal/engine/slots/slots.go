// Package slots says how many runs may be live at once on this machine. A
// person sets the number in the "slots" file of Physa's settings directory;
// without a valid one the count follows the machine's cores and memory. It
// only counts: it holds no run, limits no single run and reads no load.
package slots

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

// File is the setting's file name in Physa's settings directory.
const File = "slots"

const gib = 1 << 30

// Count returns how many runs may be live at once: the positive whole number
// on the first non-blank line of <dir>/slots, read fresh on each call, else
// the machine's default. It never fails and never returns less than 1.
func Count(dir string) int {
	if b, err := os.ReadFile(filepath.Join(dir, File)); err == nil {
		for line := range strings.Lines(string(b)) {
			if s := strings.TrimSpace(line); s != "" {
				if n, err := strconv.Atoi(s); err == nil && n > 0 {
					return n
				}
				break
			}
		}
	}
	mem, known := memTotal()
	return fallback(runtime.NumCPU(), mem, known)
}

// fallback is max(1, min(cores/2, memory GiB/4)); when memory is unknown,
// max(1, cores/2).
func fallback(cores int, mem int64, known bool) int {
	n := cores / 2
	if known {
		n = min(n, int(mem/gib/4))
	}
	return max(1, n)
}

// memTotal reads MemTotal from /proc/meminfo, in bytes.
func memTotal() (int64, bool) {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, false
	}
	for line := range bytes.Lines(b) {
		f := strings.Fields(string(line))
		if len(f) >= 2 && f[0] == "MemTotal:" {
			kb, err := strconv.ParseInt(f[1], 10, 64)
			return kb * 1024, err == nil
		}
	}
	return 0, false
}
