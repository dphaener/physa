package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func open(t *testing.T) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	s, err := Open(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, dir
}

func version(t *testing.T, s *Store) int {
	t.Helper()
	var v int
	if err := s.db.QueryRow("PRAGMA user_version").Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func newestMigration(t *testing.T) int {
	t.Helper()
	ms, err := migrations()
	if err != nil {
		t.Fatal(err)
	}
	return ms[len(ms)-1].n
}

func TestOpenCreatesFile(t *testing.T) {
	_, dir := open(t)
	if _, err := os.Stat(filepath.Join(dir, "physa.db")); err != nil {
		t.Fatal(err)
	}
}

func TestUserVersionIsNewestMigration(t *testing.T) {
	s, _ := open(t)
	ms, err := migrations()
	if err != nil {
		t.Fatal(err)
	}
	if got, want := version(t, s), ms[len(ms)-1].n; got != want {
		t.Errorf("user_version = %d, want %d", got, want)
	}
}

func TestReopenKeepsRows(t *testing.T) {
	s, dir := open(t)
	if _, err := s.db.Exec("CREATE TABLE scratch (n INTEGER); INSERT INTO scratch VALUES (7)"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s2, err := Open(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	var n int
	if err := s2.db.QueryRow("SELECT n FROM scratch").Scan(&n); err != nil || n != 7 {
		t.Errorf("row after reopen = %d, %v", n, err)
	}
}

func TestNewerDatabaseFailsToOpen(t *testing.T) {
	s, dir := open(t)
	if _, err := s.db.Exec("CREATE TABLE scratch (n INTEGER); INSERT INTO scratch VALUES (7)"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec("PRAGMA user_version = 999"); err != nil {
		t.Fatal(err)
	}
	s.Close()

	if _, err := Open(t.Context(), dir); err == nil || !strings.Contains(err.Error(), "newer physa") {
		t.Fatalf("Open error = %v, want one naming a newer physa", err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "physa.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err := db.QueryRow("SELECT count(*) FROM scratch").Scan(&n); err != nil || n != 1 {
		t.Errorf("rows = %d, %v; want 1 untouched", n, err)
	}
}

func TestMigrationTwoDropsPRChecks(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, "physa.db"))
	if err != nil {
		t.Fatal(err)
	}
	body, err := migrationFiles.ReadFile("migrations/0001_pr_checks.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		string(body),
		"INSERT INTO pr_checks VALUES (1, 'abc', 7, 't', '{}')",
		"PRAGMA user_version = 1",
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()

	s, err := Open(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got, want := version(t, s), newestMigration(t); got != want {
		t.Errorf("user_version = %d, want %d", got, want)
	}
	var n int
	if err := s.db.QueryRow("SELECT count(*) FROM sqlite_master WHERE name = 'pr_checks'").Scan(&n); err != nil || n != 0 {
		t.Errorf("pr_checks tables = %d, %v; want none", n, err)
	}
}

// TestMigration21DropsTheStoredProposal checks that a store at version 20
// holding a stored proposal, recovered rows and a propose spend row migrates
// to 21 with init_proposal gone and the recovered and spend rows kept.
func TestMigration21DropsTheStoredProposal(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, "physa.db"))
	if err != nil {
		t.Fatal(err)
	}
	ms, err := migrations()
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range ms {
		if m.n > 20 {
			break
		}
		body, err := migrationFiles.ReadFile("migrations/" + m.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(string(body)); err != nil {
			t.Fatalf("%s: %v", m.name, err)
		}
	}
	const at = "2026-11-21T09:00:00Z"
	for _, q := range []string{
		`INSERT INTO init_proposal VALUES (1, '` + at + `', '` + at + `', 'sess-1', 'm', 200000, 1000, 200, 300, '{"promise":"p"}')`,
		`INSERT INTO init_recovery VALUES ('alpha', '` + at + `', '` + at + `', 'recovered', '# alpha', '', '{}', 'sess-a', 'm', 1, 0, 10, 0, 5)`,
		`INSERT INTO init_recovery VALUES ('beta', '` + at + `', '` + at + `', 'failed', '', '', '{}', 'sess-b', 'm', 2, 0, 20, 0, 6)`,
		`INSERT INTO init_spend VALUES ('propose', 1000, 200, 300, 1500, 900, 0)`,
		`INSERT INTO init_spend VALUES ('recover', 30, 0, 11, 41, 20, 0)`,
		"PRAGMA user_version = 20",
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	db.Close()

	s, err := Open(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got := version(t, s); got != 26 {
		t.Errorf("user_version = %d, want 26", got)
	}
	var n int
	err = s.db.QueryRow("SELECT count(*) FROM init_proposal").Scan(&n)
	if !NoSuchTable(err) {
		t.Errorf("querying init_proposal = %v; want no such table", err)
	}
	t.Logf("init_proposal after the migration: %v", err)
	var caps []string
	rows, err := s.db.Query("SELECT capability, status FROM init_recovery ORDER BY capability")
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var c, st string
		if err := rows.Scan(&c, &st); err != nil {
			t.Fatal(err)
		}
		caps = append(caps, c+":"+st)
	}
	rows.Close()
	if strings.Join(caps, ",") != "alpha:recovered,beta:failed" {
		t.Errorf("init_recovery rows = %v; want alpha and beta kept", caps)
	}
	t.Logf("init_recovery rows kept: %v", caps)
	var phases []string
	rows, err = s.db.Query("SELECT phase, weighted FROM init_spend ORDER BY phase")
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var p string
		var w int
		if err := rows.Scan(&p, &w); err != nil {
			t.Fatal(err)
		}
		phases = append(phases, fmt.Sprintf("%s:%d", p, w))
	}
	rows.Close()
	if strings.Join(phases, ",") != "propose:1500,recover:41" {
		t.Errorf("init_spend rows = %v; want propose and recover kept", phases)
	}
	t.Logf("init_spend rows kept: %v", phases)
}

func TestFreshStoreMigratesToLatest(t *testing.T) {
	s, _ := open(t)
	if got := version(t, s); got != 26 {
		t.Errorf("user_version = %d, want 26", got)
	}
	var n int
	if err := s.db.QueryRow("SELECT count(*) FROM sqlite_master WHERE name = 'slice_records'").Scan(&n); err != nil || n != 1 {
		t.Errorf("slice_records tables = %d, %v; want 1", n, err)
	}
}

func TestSliceRecordRoundTrip(t *testing.T) {
	s, _ := open(t)
	at := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	want := SliceRecord{At: at, Capabilities: []string{"learning", "map"}, With: "all", Entries: []string{"no-adr", "never-cut"}, Session: "sess-1"}
	if err := s.PutSliceRecord(t.Context(), want); err != nil {
		t.Fatal(err)
	}
	got, err := s.SliceRecords(t.Context())
	if err != nil || len(got) != 1 {
		t.Fatalf("records = %v, %v", got, err)
	}
	g := got[0]
	if !g.At.Equal(want.At) || strings.Join(g.Capabilities, ",") != "learning,map" ||
		g.With != "all" || strings.Join(g.Entries, ",") != "no-adr,never-cut" || g.Session != "sess-1" {
		t.Errorf("got %+v, want %+v", g, want)
	}
}

func TestSliceRecordsNewestFirst(t *testing.T) {
	s, _ := open(t)
	t0 := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	for i, at := range []time.Time{t0, t0.Add(time.Hour), t0.Add(time.Hour)} {
		if err := s.PutSliceRecord(t.Context(), SliceRecord{At: at, Capabilities: []string{"c" + string(rune('a'+i))}}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.SliceRecords(t.Context())
	if err != nil || len(got) != 3 {
		t.Fatalf("records = %v, %v", got, err)
	}
	var order []string
	for _, r := range got {
		order = append(order, r.Capabilities[0])
	}
	if strings.Join(order, ",") != "cc,cb,ca" {
		t.Errorf("order = %v, want cc,cb,ca", order)
	}
}

func TestSliceRecordNullEntriesAndSession(t *testing.T) {
	s, _ := open(t)
	if err := s.PutSliceRecord(t.Context(), SliceRecord{At: time.Now(), Capabilities: []string{"map"}}); err != nil {
		t.Fatal(err)
	}
	var entries, session sql.NullString
	if err := s.db.QueryRow("SELECT entries, session FROM slice_records").Scan(&entries, &session); err != nil {
		t.Fatal(err)
	}
	if entries.Valid || session.Valid {
		t.Errorf("entries %v, session %v; want both null", entries, session)
	}
	got, err := s.SliceRecords(t.Context())
	if err != nil || got[0].Entries != nil || got[0].Session != "" {
		t.Errorf("read back %+v, %v", got, err)
	}
	b, err := json.Marshal(got[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"entries":null`) || !strings.Contains(string(b), `"session":null`) || strings.Contains(string(b), "budget") {
		t.Errorf("json = %s, want null entries and session, no budget", b)
	}
	b, _ = json.Marshal(SliceRecord{At: time.Now(), Entries: []string{"a", "b"}, Session: "x"})
	if !strings.Contains(string(b), `"entries":["a","b"]`) || !strings.Contains(string(b), `"session":"x"`) {
		t.Errorf("json = %s", b)
	}
}

func TestMigrationSevenKeepsOldSliceRecords(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, "physa.db"))
	if err != nil {
		t.Fatal(err)
	}
	ms, err := migrations()
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range ms {
		if m.n > 6 {
			break
		}
		body, err := migrationFiles.ReadFile("migrations/" + m.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(string(body)); err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{
		`INSERT INTO slice_records (at, capabilities, "with", budget, session) VALUES ('2026-11-01T12:00:00Z', '["map"]', 'all', 500, 's1')`,
		`INSERT INTO slice_records (at, capabilities, "with", budget, session) VALUES ('2026-11-02T12:00:00Z', '["init"]', '', NULL, NULL)`,
		"PRAGMA user_version = 6",
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()

	s, err := Open(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got, want := version(t, s), newestMigration(t); got != want {
		t.Errorf("user_version = %d, want %d", got, want)
	}
	got, err := s.SliceRecords(t.Context())
	if err != nil || len(got) != 2 {
		t.Fatalf("records = %v, %v; want 2 kept", got, err)
	}
	if got[0].Capabilities[0] != "init" || got[1].Capabilities[0] != "map" || got[1].With != "all" || got[1].Session != "s1" {
		t.Errorf("records = %+v", got)
	}
	for _, r := range got {
		if r.Entries != nil {
			t.Errorf("entries = %v, want none", r.Entries)
		}
	}
	var n int
	if err := s.db.QueryRow("SELECT count(*) FROM pragma_table_info('slice_records') WHERE name = 'budget'").Scan(&n); err != nil || n != 0 {
		t.Errorf("budget columns = %d, %v; want 0", n, err)
	}
	if err := s.db.QueryRow("SELECT count(*) FROM pragma_table_info('slice_records') WHERE name = 'entries'").Scan(&n); err != nil || n != 1 {
		t.Errorf("entries columns = %d, %v; want 1", n, err)
	}
}

func TestConcurrentOpenMigrates(t *testing.T) {
	dir := t.TempDir()
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s, err := Open(t.Context(), dir)
			if err != nil {
				errs <- err
				return
			}
			s.Close()
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

func TestEngineTables(t *testing.T) {
	s, _ := open(t)
	want := map[string][]string{
		"ideas":   {"id", "slug", "text", "person", "created_at", "updated_at"},
		"pitches": {"id", "idea_id", "problem", "appetite_tokens", "solution", "scope", "signal", "rabbit_holes", "no_gos", "person", "created_at", "updated_at"},
		"pursuits": {"id", "slug", "idea_id", "pitch_id", "person", "spent_tokens", "state", "stop_reason", "created_at", "started_at", "ended_at",
			"appetite_tokens", "signal_claim", "signal_for", "signal_against", "signal_window", "signal_resolver",
			"driven_by", "driven_at", "drive_forge_failures", "drive_forge_next_at"},
		"plans":          {"id", "pursuit_id", "created_at"},
		"plan_revisions": {"id", "plan_id", "n", "changes", "reason", "person", "created_at"},
		"events":         {"id", "at", "kind", "subject", "subject_id", "person", "data"},
		"intents":        {"id", "kind", "payload", "state", "attempts", "next_at", "last_error", "result", "created_at", "done_at"},
		"timers":         {"id", "kind", "key", "due_at", "payload"},
	}
	for table, cols := range want {
		rows, err := s.DB().Query("SELECT name FROM pragma_table_info(?)", table)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for rows.Next() {
			var c string
			if err := rows.Scan(&c); err != nil {
				t.Fatal(err)
			}
			got = append(got, c)
		}
		rows.Close()
		if strings.Join(got, ",") != strings.Join(cols, ",") {
			t.Errorf("%s columns = %v, want %v", table, got, cols)
		}
	}
}

func TestEngineTableChecks(t *testing.T) {
	s, _ := open(t)
	const now = "2026-11-01T12:00:00Z"
	if _, err := s.db.Exec(`INSERT INTO ideas (id, slug, text, person, created_at, updated_at) VALUES (1, 'a', 't', 'p', ?, ?)`, now, now); err != nil {
		t.Fatal(err)
	}
	for name, q := range map[string]string{
		"paused pursuit":       `INSERT INTO pursuits (slug, idea_id, person, appetite_tokens, state, created_at) VALUES ('b', 1, 'p', 10, 'paused', '` + now + `')`,
		"zero appetite":        `INSERT INTO pursuits (slug, idea_id, person, appetite_tokens, created_at) VALUES ('z', 1, 'p', 0, '` + now + `')`,
		"pursuit without idea": `INSERT INTO pursuits (slug, idea_id, person, appetite_tokens, created_at) VALUES ('c', 99, 'p', 10, '` + now + `')`,
	} {
		if _, err := s.db.Exec(q); err == nil {
			t.Errorf("%s was accepted, want refused", name)
		}
	}
	if _, err := s.db.Exec(`INSERT INTO pursuits (slug, idea_id, person, appetite_tokens, created_at) VALUES ('ok', 1, 'p', 10, ?)`, now); err != nil {
		t.Errorf("a valid pursuit was refused: %v", err)
	}
	if _, err := s.db.Exec(`INSERT INTO pursuits (slug, idea_id, person, created_at) VALUES ('open', 1, 'p', ?)`, now); err != nil {
		t.Errorf("a pursuit with no appetite was refused: %v", err)
	}
}

func TestPlanTables(t *testing.T) {
	s, _ := open(t)
	if got := version(t, s); got != 26 {
		t.Fatalf("user_version = %d, want 26", got)
	}
	for _, table := range []string{"changes", "session_changes", "spends", "needs_you"} {
		var n int
		if err := s.db.QueryRow("SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?", table).Scan(&n); err != nil || n != 1 {
			t.Errorf("%s tables = %d, %v; want 1", table, n, err)
		}
	}
}

func TestPlanTableChecks(t *testing.T) {
	s, _ := open(t)
	const now = "2026-11-01T12:00:00Z"
	for _, q := range []string{
		`INSERT INTO ideas (id, slug, text, person, created_at, updated_at) VALUES (1, 'a', 't', 'p', '` + now + `', '` + now + `')`,
		`INSERT INTO pursuits (id, slug, idea_id, person, appetite_tokens, created_at) VALUES (1, 'b', 1, 'p', 10, '` + now + `')`,
	} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	for name, q := range map[string]string{
		"bad change state": `INSERT INTO changes (pursuit_id, name, capability, state, created_at, updated_at) VALUES (1, 'x', 'c', 'merged', '` + now + `', '` + now + `')`,
		"bad kind":         `INSERT INTO needs_you (person, kind, text, created_at) VALUES ('p', 'other', 't', '` + now + `')`,
		"negative tokens":  `INSERT INTO spends (pursuit_id, session, tokens, at) VALUES (1, 's', -1, '` + now + `')`,
	} {
		if _, err := s.db.Exec(q); err == nil {
			t.Errorf("%s was accepted, want refused", name)
		}
	}
	if _, err := s.db.Exec(`INSERT INTO spends (pursuit_id, session, tokens, at) VALUES (1, 's', 5, ?)`, now); err != nil {
		t.Errorf("a valid spend was refused: %v", err)
	}
}

func TestOpenReadOnlyReadsAndRefusesWrites(t *testing.T) {
	s, dir := open(t)
	if _, err := s.db.Exec(`INSERT INTO ideas (slug, text, person, created_at, updated_at) VALUES ('a', 't', 'p', 'n', 'n')`); err != nil {
		t.Fatal(err)
	}
	db, err := OpenReadOnly(t.Context(), filepath.Join(dir, "physa.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err := db.QueryRow("SELECT count(*) FROM ideas").Scan(&n); err != nil || n != 1 {
		t.Errorf("read = %d, %v; want 1", n, err)
	}
	if _, err := db.Exec(`INSERT INTO ideas (slug, text, person, created_at, updated_at) VALUES ('b', 't', 'p', 'n', 'n')`); err == nil {
		t.Error("a write through the read-only handle was accepted")
	}
}

func TestOpenReadOnlyMissingFile(t *testing.T) {
	dir := t.TempDir()
	_, err := OpenReadOnly(t.Context(), filepath.Join(dir, "physa.db"))
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("err = %v, want one wrapping fs.ErrNotExist", err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("the open created %d entries, want none", len(entries))
	}
}

func TestEvidenceTables(t *testing.T) {
	s, _ := open(t)
	for _, table := range []string{"evidence", "evidence_polls"} {
		var n int
		if err := s.db.QueryRow("SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?", table).Scan(&n); err != nil || n != 1 {
			t.Errorf("%s tables = %d, %v; want 1", table, n, err)
		}
	}
	rows, err := s.db.Query("SELECT name FROM pragma_table_info('evidence')")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(name, "weight") || strings.Contains(name, "strength") {
			t.Errorf("evidence has a %s column, want none", name)
		}
	}
}

func TestEvidenceUnique(t *testing.T) {
	s, _ := open(t)
	const q = `INSERT INTO evidence (kind, commit_id, pr, at, source, recorded_at) VALUES ('landed', 'abc', 0, '2026-11-01T12:00:00Z', 'vcs', '2026-11-01T12:00:00Z')`
	if _, err := s.db.Exec(q); err != nil {
		t.Fatal(err)
	}
	_, err := s.db.Exec(q)
	if err == nil || !strings.Contains(err.Error(), "UNIQUE constraint failed") {
		t.Fatalf("duplicate evidence row: err = %v, want a UNIQUE failure", err)
	}
	if _, err := s.db.Exec(`INSERT INTO evidence_polls (id) VALUES (1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO evidence_polls (id) VALUES (2)`); err == nil {
		t.Error("a second evidence_polls row was accepted, want one per store")
	}
}

func TestRunTables(t *testing.T) {
	s, _ := open(t)
	for _, table := range []string{"runs", "run_outcomes", "run_asks", "run_calls", "run_findings"} {
		var n int
		if err := s.db.QueryRow("SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?", table).Scan(&n); err != nil || n != 1 {
			t.Errorf("%s tables = %d, %v; want 1", table, n, err)
		}
	}
}

func TestRunOutcomeChecks(t *testing.T) {
	s, _ := open(t)
	const now = "2026-11-01T12:00:00Z"
	for _, q := range []string{
		`INSERT INTO ideas (id, slug, text, person, created_at, updated_at) VALUES (1, 'a', 't', 'p', '` + now + `', '` + now + `')`,
		`INSERT INTO pursuits (id, slug, idea_id, person, created_at) VALUES (1, 'b', 1, 'p', '` + now + `')`,
		`INSERT INTO changes (id, pursuit_id, name, capability, created_at, updated_at) VALUES (1, 1, 'x', 'c', '` + now + `', '` + now + `')`,
		`INSERT INTO runs (id, pursuit_id, change_id, plan_revision, level, state, started_at) VALUES (1, 1, 1, 1, 0, 'working', '` + now + `')`,
	} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	for name, q := range map[string]string{
		"verdict maybe":    `INSERT INTO run_outcomes (run_id, item, verdict, commit_sha, vouched_by, at) VALUES (1, 1, 'maybe', 'c', 'v', '` + now + `')`,
		"empty vouched_by": `INSERT INTO run_outcomes (run_id, item, verdict, commit_sha, vouched_by, at) VALUES (1, 1, 'passed', 'c', '', '` + now + `')`,
		"item zero":        `INSERT INTO run_outcomes (run_id, item, verdict, commit_sha, vouched_by, at) VALUES (1, 0, 'passed', 'c', 'v', '` + now + `')`,
		"level four":       `INSERT INTO runs (pursuit_id, change_id, plan_revision, level, state, started_at) VALUES (1, 1, 1, 4, 'working', '` + now + `')`,
		"no revision":      `INSERT INTO runs (pursuit_id, change_id, level, state, started_at) VALUES (1, 1, 1, 'working', '` + now + `')`,
		"finding by owner": `INSERT INTO run_findings (run_id, check_name, level, text, said_by, at) VALUES (1, 'c', 'l', 't', 'physa', '` + now + `')`,
	} {
		if _, err := s.db.Exec(q); err == nil {
			t.Errorf("%s was accepted, want refused", name)
		}
	}
	if _, err := s.db.Exec(`INSERT INTO run_outcomes (run_id, item, verdict, commit_sha, vouched_by, at) VALUES (1, 1, 'judged', 'c', 'v', ?)`, now); err != nil {
		t.Errorf("a valid outcome was refused: %v", err)
	}
}

// runVerdictColumns lists the columns migration 24 adds to runs.
var runVerdictColumns = []string{"verdict", "verdict_commit", "verdict_reasons", "verdict_at"}

func runColumns(t *testing.T, s *Store) map[string]bool {
	t.Helper()
	rows, err := s.db.Query("SELECT name FROM pragma_table_info('runs')")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	got := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		got[name] = true
	}
	return got
}

func TestFreshStoreHasTheRunVerdictColumns(t *testing.T) {
	s, _ := open(t)
	cols := runColumns(t, s)
	for _, c := range runVerdictColumns {
		if !cols[c] {
			t.Errorf("runs has no column %s", c)
		}
	}
	t.Logf("runs columns: %v", cols)
}

// TestMigration24AddsTheRunVerdictColumns checks that a store at version 23
// holding a run migrates on (now to 26) keeping the run, with the four verdict
// columns NULL until a verdict is decided.
func TestMigration24AddsTheRunVerdictColumns(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, "physa.db"))
	if err != nil {
		t.Fatal(err)
	}
	ms, err := migrations()
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range ms {
		if m.n > 23 {
			break
		}
		body, err := migrationFiles.ReadFile("migrations/" + m.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(string(body)); err != nil {
			t.Fatalf("%s: %v", m.name, err)
		}
	}
	const at = "2026-12-01T09:00:00Z"
	for _, q := range []string{
		`INSERT INTO runs (id, pursuit_id, change_id, plan_revision, level, state, commit_sha, started_at) VALUES (7, 1, 1, 1, 0, 'running', 'abc', '` + at + `')`,
		"PRAGMA user_version = 23",
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	db.Close()

	s, err := Open(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got := version(t, s); got != 26 {
		t.Errorf("user_version = %d, want 26", got)
	}
	cols := runColumns(t, s)
	for _, c := range runVerdictColumns {
		if !cols[c] {
			t.Errorf("runs has no column %s after the upgrade", c)
		}
	}
	var commit string
	var verdict, vcommit, reasons, vat sql.NullString
	if err := s.db.QueryRow("SELECT commit_sha, verdict, verdict_commit, verdict_reasons, verdict_at FROM runs WHERE id = 7").
		Scan(&commit, &verdict, &vcommit, &reasons, &vat); err != nil {
		t.Fatal(err)
	}
	if commit != "abc" || verdict.Valid || vcommit.Valid || reasons.Valid || vat.Valid {
		t.Errorf("run 7 = %q %v %v %v %v; want the run kept and all four columns NULL", commit, verdict, vcommit, reasons, vat)
	}
	t.Logf("run 7 kept, verdict columns NULL")
}

// TestMigration25AddsTheLoopsState checks that a store at version 24 holding a
// pursuit, a change, a run and two Needs you items migrates to 25 keeping the
// items, with the loop's columns empty and the widened kind check in force.
func TestMigration25AddsTheLoopsState(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, "physa.db"))
	if err != nil {
		t.Fatal(err)
	}
	ms, err := migrations()
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range ms {
		if m.n > 24 {
			break
		}
		body, err := migrationFiles.ReadFile("migrations/" + m.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(string(body)); err != nil {
			t.Fatalf("%s: %v", m.name, err)
		}
	}
	const at = "2026-12-02T09:00:00Z"
	const done = "2026-12-02T10:00:00Z"
	for _, q := range []string{
		`INSERT INTO ideas (id, slug, text, person, created_at, updated_at) VALUES (1, 'i', 't', 'p', '` + at + `', '` + at + `')`,
		`INSERT INTO pursuits (id, slug, idea_id, person, created_at) VALUES (1, 'pu', 1, 'p', '` + at + `')`,
		`INSERT INTO changes (id, pursuit_id, name, capability, created_at, updated_at) VALUES (1, 1, 'c', 'cap', '` + at + `', '` + at + `')`,
		`INSERT INTO runs (id, pursuit_id, change_id, plan_revision, level, state, started_at) VALUES (1, 1, 1, 1, 0, 'running', '` + at + `')`,
		`INSERT INTO needs_you (id, person, kind, pursuit_id, text, created_at, done_at) VALUES (3, 'p', 'appetite', 1, 'half spent', '` + at + `', NULL)`,
		`INSERT INTO needs_you (id, person, kind, pursuit_id, text, created_at, done_at) VALUES (9, 'q', 'breaker', 1, 'stopped', '` + at + `', '` + done + `')`,
		"PRAGMA user_version = 24",
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	db.Close()

	s, err := Open(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got := version(t, s); got != 26 {
		t.Errorf("user_version = %d, want 26", got)
	}
	type item struct {
		id                     int
		person, kind, text, at string
		done                   sql.NullString
	}
	var got []item
	rows, err := s.db.Query("SELECT id, person, kind, text, created_at, done_at FROM needs_you ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.id, &it.person, &it.kind, &it.text, &it.at, &it.done); err != nil {
			t.Fatal(err)
		}
		got = append(got, it)
	}
	rows.Close()
	want := []item{
		{3, "p", "appetite", "half spent", at, sql.NullString{}},
		{9, "q", "breaker", "stopped", at, sql.NullString{String: done, Valid: true}},
	}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("needs_you = %+v, want %+v", got, want)
	}

	var by, drivenAt, next, prState, seen, againAt sql.NullString
	var failures int
	var againRun sql.NullInt64
	if err := s.db.QueryRow("SELECT driven_by, driven_at, drive_forge_failures, drive_forge_next_at FROM pursuits WHERE id = 1").
		Scan(&by, &drivenAt, &failures, &next); err != nil {
		t.Fatal(err)
	}
	if by.Valid || drivenAt.Valid || failures != 0 || next.Valid {
		t.Errorf("pursuit = %v %v %d %v; want NULL, NULL, 0, NULL", by, drivenAt, failures, next)
	}
	if err := s.db.QueryRow("SELECT pr_state, pr_seen_at FROM runs WHERE id = 1").Scan(&prState, &seen); err != nil {
		t.Fatal(err)
	}
	if prState.Valid || seen.Valid {
		t.Errorf("run = %v %v; want NULL, NULL", prState, seen)
	}
	if err := s.db.QueryRow("SELECT again_at, again_run FROM changes WHERE id = 1").Scan(&againAt, &againRun); err != nil {
		t.Fatal(err)
	}
	if againAt.Valid || againRun.Valid {
		t.Errorf("change = %v %v; want NULL, NULL", againAt, againRun)
	}
	var n int
	if err := s.db.QueryRow("SELECT count(*) FROM sqlite_master WHERE type = 'index' AND name = 'needs_you_person'").Scan(&n); err != nil || n != 1 {
		t.Errorf("needs_you_person indexes = %d, %v; want 1", n, err)
	}

	if _, err := s.db.Exec(`INSERT INTO needs_you (person, kind, pursuit_id, text, created_at, change_id, run_id, done_by) VALUES ('p', 'abandoned', 1, 'PR closed', ?, 1, 1, NULL)`, at); err != nil {
		t.Errorf("an abandoned item was refused: %v", err)
	}
	for name, q := range map[string]string{
		"refuses a bogus kind":         `INSERT INTO needs_you (person, kind, text, created_at) VALUES ('p', 'bogus', 't', '` + at + `')`,
		"refuses a NULL person":        `INSERT INTO needs_you (person, kind, text, created_at) VALUES (NULL, 'appetite', 't', '` + at + `')`,
		"refuses a NULL text":          `INSERT INTO needs_you (person, kind, text, created_at) VALUES ('p', 'appetite', NULL, '` + at + `')`,
		"refuses a bogus pr_state":     `UPDATE runs SET pr_state = 'bogus' WHERE id = 1`,
		"refuses an unknown change_id": `INSERT INTO needs_you (person, kind, text, created_at, change_id) VALUES ('p', 'abandoned', 't', '` + at + `', 99)`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := s.db.Exec(q); err == nil {
				t.Errorf("%s was accepted, want refused", name)
			} else {
				t.Logf("refused: %v", err)
			}
		})
	}
}

const at26 = "2026-12-03T09:00:00Z"

// storeAt25 builds a store at version 25 in a temp dir, holding a pursuit, a
// change, a run, an ask and Needs you items of each of the three old kinds
// with explicit ids, then opens it, which migrates it to 26.
func storeAt25(t *testing.T) *Store {
	t.Helper()
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, "physa.db"))
	if err != nil {
		t.Fatal(err)
	}
	ms, err := migrations()
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range ms {
		if m.n > 25 {
			break
		}
		body, err := migrationFiles.ReadFile("migrations/" + m.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(string(body)); err != nil {
			t.Fatalf("%s: %v", m.name, err)
		}
	}
	const done = "2026-12-03T10:00:00Z"
	for _, q := range []string{
		`INSERT INTO ideas (id, slug, text, person, created_at, updated_at) VALUES (1, 'i', 't', 'p', '` + at26 + `', '` + at26 + `')`,
		`INSERT INTO pursuits (id, slug, idea_id, person, created_at) VALUES (1, 'pu', 1, 'p', '` + at26 + `')`,
		`INSERT INTO changes (id, pursuit_id, name, capability, created_at, updated_at) VALUES (1, 1, 'c', 'cap', '` + at26 + `', '` + at26 + `')`,
		`INSERT INTO runs (id, pursuit_id, change_id, plan_revision, level, state, started_at) VALUES (1, 1, 1, 1, 0, 'running', '` + at26 + `')`,
		`INSERT INTO run_asks (id, run_id, question, at) VALUES (4, 1, 'which way?', '` + at26 + `')`,
		`INSERT INTO needs_you (id, person, kind, pursuit_id, text, created_at, done_at) VALUES (3, 'p', 'appetite', 1, 'half spent', '` + at26 + `', NULL)`,
		`INSERT INTO needs_you (id, person, kind, pursuit_id, text, created_at, done_at) VALUES (9, 'q', 'breaker', 1, 'stopped', '` + at26 + `', '` + done + `')`,
		`INSERT INTO needs_you (id, person, kind, pursuit_id, text, created_at, done_at, change_id, run_id, done_by) VALUES (12, 'p', 'abandoned', 1, 'PR closed', '` + at26 + `', '` + done + `', 1, 1, 'q')`,
		"PRAGMA user_version = 25",
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	db.Close()
	s, err := Open(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// TestMigration26AddsNeedsYouItsKinds checks that a store at version 25
// holding Needs you items of the three old kinds migrates to 26 keeping every
// item with its id and every column, with both indexes, the new kinds
// accepted, and the ask and the run kept with their new columns NULL.
func TestMigration26AddsNeedsYouItsKinds(t *testing.T) {
	s := storeAt25(t)
	if got := version(t, s); got != 26 {
		t.Errorf("user_version = %d, want 26", got)
	}
	type item struct {
		id                     int
		person, kind, text, at string
		pursuit, change, run   sql.NullInt64
		done, doneBy           sql.NullString
		ask                    sql.NullInt64
	}
	rows, err := s.db.Query("SELECT id, person, kind, pursuit_id, text, created_at, done_at, change_id, run_id, done_by, ask_id FROM needs_you ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}
	var got []item
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.id, &it.person, &it.kind, &it.pursuit, &it.text, &it.at, &it.done, &it.change, &it.run, &it.doneBy, &it.ask); err != nil {
			t.Fatal(err)
		}
		got = append(got, it)
	}
	rows.Close()
	n := func(v int64) sql.NullInt64 { return sql.NullInt64{Int64: v, Valid: true} }
	str := func(v string) sql.NullString { return sql.NullString{String: v, Valid: true} }
	const done = "2026-12-03T10:00:00Z"
	want := []item{
		{3, "p", "appetite", "half spent", at26, n(1), sql.NullInt64{}, sql.NullInt64{}, sql.NullString{}, sql.NullString{}, sql.NullInt64{}},
		{9, "q", "breaker", "stopped", at26, n(1), sql.NullInt64{}, sql.NullInt64{}, str(done), sql.NullString{}, sql.NullInt64{}},
		{12, "p", "abandoned", "PR closed", at26, n(1), n(1), n(1), str(done), str("q"), sql.NullInt64{}},
	}
	if len(got) != len(want) {
		t.Fatalf("needs_you = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("needs_you[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
	for _, name := range []string{"needs_you_person", "needs_you_run"} {
		var c int
		if err := s.db.QueryRow("SELECT count(*) FROM sqlite_master WHERE type = 'index' AND name = ?", name).Scan(&c); err != nil || c != 1 {
			t.Errorf("%s indexes = %d, %v; want 1", name, c, err)
		}
	}
	for _, kind := range []string{"ask", "stall", "error"} {
		if _, err := s.db.Exec(`INSERT INTO needs_you (person, kind, pursuit_id, text, created_at, change_id, run_id, ask_id) VALUES ('p', ?, 1, 't', ?, 1, 1, 4)`, kind, at26); err != nil {
			t.Errorf("a %s item was refused: %v", kind, err)
		}
	}
	var answer, by, answeredAt sql.NullString
	if err := s.db.QueryRow("SELECT answer, answered_by, answered_at FROM run_asks WHERE id = 4").Scan(&answer, &by, &answeredAt); err != nil {
		t.Fatal(err)
	}
	if answer.Valid || by.Valid || answeredAt.Valid {
		t.Errorf("ask 4 answer columns = %v %v %v; want NULL", answer, by, answeredAt)
	}
	var progress, reported sql.NullString
	if err := s.db.QueryRow("SELECT progress_at, reported_state FROM runs WHERE id = 1").Scan(&progress, &reported); err != nil {
		t.Fatal(err)
	}
	if progress.Valid || reported.Valid {
		t.Errorf("run 1 = %v %v; want NULL, NULL", progress, reported)
	}
	t.Logf("3 items kept with ids 3, 9, 12; ask 4 and run 1 kept with NULL new columns")
}

// TestMigration26RefusesBadRows checks the store refuses a bogus kind, a NULL
// person, a NULL text, an unknown ask_id and a bogus reported_state.
func TestMigration26RefusesBadRows(t *testing.T) {
	s := storeAt25(t)
	for name, q := range map[string]string{
		"refuses a bogus kind":           `INSERT INTO needs_you (person, kind, text, created_at) VALUES ('p', 'bogus', 't', '` + at26 + `')`,
		"refuses a NULL person":          `INSERT INTO needs_you (person, kind, text, created_at) VALUES (NULL, 'ask', 't', '` + at26 + `')`,
		"refuses a NULL text":            `INSERT INTO needs_you (person, kind, text, created_at) VALUES ('p', 'ask', NULL, '` + at26 + `')`,
		"refuses an unknown ask_id":      `INSERT INTO needs_you (person, kind, text, created_at, ask_id) VALUES ('p', 'ask', 't', '` + at26 + `', 99)`,
		"refuses a bogus reported_state": `UPDATE runs SET reported_state = 'bogus' WHERE id = 1`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := s.db.Exec(q); err == nil {
				t.Errorf("%s was accepted, want refused", name)
			} else {
				t.Logf("refused: %v", err)
			}
		})
	}
}
