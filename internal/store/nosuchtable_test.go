package store

import (
	"database/sql"
	"errors"
	"fmt"
	"testing"
)

func TestNoSuchTable(t *testing.T) {
	s, _ := open(t)
	var n int
	missing := s.db.QueryRow("SELECT count(*) FROM no_such_thing").Scan(&n)
	syntax := s.db.QueryRow("SELEC nothing").Scan(&n)
	if missing == nil || syntax == nil {
		t.Fatalf("queries should fail: %v, %v", missing, syntax)
	}
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"driver error", missing, true},
		{"wrapped driver error", fmt.Errorf("reading: %w", missing), true},
		{"nil", nil, false},
		{"no rows", sql.ErrNoRows, false},
		{"text alone", errors.New("no such table: x"), false},
		{"syntax error", syntax, false},
	}
	for _, tc := range tests {
		if got := NoSuchTable(tc.err); got != tc.want {
			t.Errorf("%s: NoSuchTable(%v) = %v, want %v", tc.name, tc.err, got, tc.want)
		}
	}
}
