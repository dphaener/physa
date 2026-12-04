package slots

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestFallback(t *testing.T) {
	tests := []struct {
		name  string
		cores int
		gib   int64
		known bool
		want  int
	}{
		{"one core", 1, 16, true, 1},
		{"8 cores 16 GiB", 8, 16, true, 4},
		{"16 cores 8 GiB", 16, 8, true, 2},
		{"64 cores 4 GiB", 64, 4, true, 1},
		{"tiny memory", 8, 1, true, 1},
		{"memory unknown", 8, 0, false, 4},
		{"memory unknown one core", 1, 0, false, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := fallback(tt.cores, tt.gib*gib, tt.known); got != tt.want {
				t.Fatalf("fallback = %d, want %d", got, tt.want)
			}
		})
	}
}

func machineDefault() int {
	mem, known := memTotal()
	return fallback(runtime.NumCPU(), mem, known)
}

func write(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, File), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestCountNoFile(t *testing.T) {
	if got, want := Count(t.TempDir()), machineDefault(); got != want || got < 1 {
		t.Fatalf("Count = %d, want %d", got, want)
	}
}

func TestCountGoodFile(t *testing.T) {
	for _, c := range []struct {
		name, content string
		want          int
	}{
		{"plain", "7", 7},
		{"spaces and newline", "  3  \n", 3},
		{"blank lines first", "\n\n5\nignored\n", 5},
		{"large", "100\n", 100},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := Count(write(t, c.content)); got != c.want {
				t.Fatalf("Count = %d, want %d", got, c.want)
			}
		})
	}
}

func TestCountBadFile(t *testing.T) {
	for _, content := range []string{"0", "-2", "many", "", "\n \n", "2.5", "many\n4\n"} {
		t.Run(content, func(t *testing.T) {
			got := Count(write(t, content))
			if want := machineDefault(); got != want || got < 1 {
				t.Fatalf("Count(%q) = %d, want default %d", content, got, want)
			}
		})
	}
}
