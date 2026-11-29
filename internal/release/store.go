package release

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	_ "modernc.org/sqlite" // the database/sql driver
)

// ErrNotFound is returned for a flag the store doesn't have.
var ErrNotFound = errors.New("no such flag")

// ErrExists is returned when adding a flag the store already has.
var ErrExists = errors.New("the flag already exists")

// A Flag is one idea's switch and where it stands.
type Flag struct {
	Key    string
	Rung   Rung
	Policy Policy
	// Auto says the server widens it by itself whenever it has earned it.
	Auto bool
	// Epoch counts the times it fell to dark, so a climb after a fall
	// starts its counts afresh.
	Epoch int
	// Fallen says the guardrail or a person turned it off and no person has
	// widened it since; the server never widens a fallen flag by itself.
	Fallen  bool
	Changed time.Time
}

// A Move is one change of a flag's rung, kept forever.
type Move struct {
	At       time.Time
	Kind     string // added, widened, rolled back, turned off
	From, To Rung
	By, Why  string
}

// Move kinds.
const (
	Added      = "added"
	Widened    = "widened"
	RolledBack = "rolled back"
	TurnedOff  = "turned off"
)

// Store keeps flags, their counts and their moves in one SQLite file.
type Store struct {
	db  *sql.DB
	now func() time.Time
}

const schema = `
CREATE TABLE IF NOT EXISTS flags (
	key TEXT PRIMARY KEY, rung INTEGER NOT NULL, bar INTEGER NOT NULL, internal_bar INTEGER NOT NULL, margin REAL NOT NULL, dwell_ms INTEGER NOT NULL,
	auto INTEGER NOT NULL, epoch INTEGER NOT NULL DEFAULT 0, fallen INTEGER NOT NULL DEFAULT 0, changed TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS counts (
	key TEXT NOT NULL, epoch INTEGER NOT NULL, rung INTEGER NOT NULL, value INTEGER NOT NULL, internal INTEGER NOT NULL,
	users INTEGER NOT NULL DEFAULT 0, exposures INTEGER NOT NULL DEFAULT 0, errors INTEGER NOT NULL DEFAULT 0, successes INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (key, epoch, rung, value, internal));
CREATE TABLE IF NOT EXISTS seen (
	key TEXT NOT NULL, epoch INTEGER NOT NULL, rung INTEGER NOT NULL, value INTEGER NOT NULL, internal INTEGER NOT NULL, person TEXT NOT NULL,
	PRIMARY KEY (key, epoch, rung, value, internal, person));
CREATE TABLE IF NOT EXISTS moves (
	id INTEGER PRIMARY KEY, key TEXT NOT NULL, at TEXT NOT NULL, kind TEXT NOT NULL,
	rung_from INTEGER NOT NULL, rung_to INTEGER NOT NULL, by TEXT NOT NULL, why TEXT NOT NULL);
`

// Open opens the store at path, creating it when it doesn't exist.
func Open(ctx context.Context, path string) (*Store, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(5000)&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, schema); err != nil {
		return nil, errors.Join(fmt.Errorf("open %s: %w", path, err), db.Close())
	}
	return &Store{db: db, now: time.Now}, nil
}

// Close closes the store.
func (s *Store) Close() error { return s.db.Close() }

// Add stores a new flag, dark, under p.
func (s *Store) Add(ctx context.Context, key string, p Policy, auto bool, by string) (Flag, error) {
	at := s.now().UTC()
	err := s.tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO flags (key, rung, bar, internal_bar, margin, dwell_ms, auto, changed) VALUES (?, 0, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (key) DO NOTHING`, key, p.Bar, p.InternalBar, p.Margin, p.Dwell.Milliseconds(), auto, at.Format(time.RFC3339Nano))
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrExists
		}
		return addMove(ctx, tx, key, at, Move{Kind: Added, From: Dark, To: Dark, By: by, Why: "lands dark"})
	})
	if err != nil {
		return Flag{}, err
	}
	return s.Flag(ctx, key)
}

// Flag reads the flag keyed key.
func (s *Store) Flag(ctx context.Context, key string) (Flag, error) {
	fs, err := s.flags(ctx, "WHERE key = ?", key)
	if err != nil {
		return Flag{}, err
	}
	if len(fs) == 0 {
		return Flag{}, ErrNotFound
	}
	return fs[0], nil
}

// Flags reads every flag, by key.
func (s *Store) Flags(ctx context.Context) ([]Flag, error) { return s.flags(ctx, "") }

func (s *Store) flags(ctx context.Context, where string, args ...any) ([]Flag, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT key, rung, bar, internal_bar, margin, dwell_ms, auto, epoch, fallen, changed FROM flags `+where+` ORDER BY key`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Flag
	for rows.Next() {
		var f Flag
		var changed string
		var dwell int64
		if err := rows.Scan(&f.Key, &f.Rung, &f.Policy.Bar, &f.Policy.InternalBar, &f.Policy.Margin, &dwell, &f.Auto, &f.Epoch, &f.Fallen, &changed); err != nil {
			return nil, err
		}
		f.Policy.Dwell = time.Duration(dwell) * time.Millisecond
		f.Changed, _ = time.Parse(time.RFC3339Nano, changed)
		out = append(out, f)
	}
	return out, rows.Err()
}

// A Tally is what one report adds for one person: an exposure from an
// evaluation, or an error or a completion from an event, under the value
// the flag gave them.
type Tally struct {
	Person                       string
	Value, Internal              bool
	Exposures, Errors, Successes int
}

// Count adds t at f's current epoch and rung, counting t's person once. An
// error or completion with a person counts where that person was last
// exposed with that value, so an event that arrives after the flag moved
// stays with the rung that caused it.
func (s *Store) Count(ctx context.Context, f Flag, t Tally) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		if t.Exposures == 0 && t.Person != "" {
			err := tx.QueryRowContext(ctx, `SELECT epoch, rung FROM seen WHERE key = ? AND value = ? AND internal = ? AND person = ?
				ORDER BY rowid DESC LIMIT 1`, f.Key, t.Value, t.Internal, t.Person).Scan(&f.Epoch, &f.Rung)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		users := 0
		if t.Exposures > 0 && t.Person != "" {
			res, err := tx.ExecContext(ctx, `INSERT INTO seen (key, epoch, rung, value, internal, person) VALUES (?, ?, ?, ?, ?, ?)
				ON CONFLICT DO NOTHING`, f.Key, f.Epoch, f.Rung, t.Value, t.Internal, t.Person)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n > 0 {
				users = 1
			}
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO counts (key, epoch, rung, value, internal, users, exposures, errors, successes)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (key, epoch, rung, value, internal) DO UPDATE SET users = users + excluded.users,
				exposures = exposures + excluded.exposures, errors = errors + excluded.errors, successes = successes + excluded.successes`,
			f.Key, f.Epoch, f.Rung, t.Value, t.Internal, users, t.Exposures, t.Errors, t.Successes)
		return err
	})
}

// Evidence reads what Judge needs for f, as Evidence says: at dark and
// internal, internal people against themselves while dark; from 5% to 95%,
// everyone else with it on against with it off at this rung; at everyone,
// against the 95% rung's off group.
func (s *Store) Evidence(ctx context.Context, f Flag) (Evidence, error) {
	e := Evidence{Since: s.now().Sub(f.Changed)}
	var err error
	switch {
	case f.Rung <= Internal:
		e.Baseline, err = s.sum(ctx, `key = ? AND rung = 0 AND value = 0 AND internal = 1`, f.Key)
		if err == nil && f.Rung == Internal {
			e.On, err = s.sum(ctx, `key = ? AND epoch = ? AND rung = 1 AND value = 1 AND internal = 1`, f.Key, f.Epoch)
		}
	case f.Rung < Everyone:
		e.On, err = s.sum(ctx, `key = ? AND epoch = ? AND rung = ? AND value = 1 AND internal = 0`, f.Key, f.Epoch, f.Rung)
		if err == nil {
			e.Baseline, err = s.sum(ctx, `key = ? AND epoch = ? AND rung = ? AND value = 0 AND internal = 0`, f.Key, f.Epoch, f.Rung)
		}
	default:
		e.Historic = true
		e.On, err = s.sum(ctx, `key = ? AND epoch = ? AND rung = ? AND value = 1 AND internal = 0`, f.Key, f.Epoch, Everyone)
		if err == nil {
			e.Baseline, err = s.sum(ctx, `key = ? AND epoch = ? AND rung = ? AND value = 0 AND internal = 0`, f.Key, f.Epoch, NinetyFive)
		}
	}
	return e, err
}

func (s *Store) sum(ctx context.Context, where string, args ...any) (Counts, error) {
	var c Counts
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(users), 0), COALESCE(SUM(exposures), 0), COALESCE(SUM(errors), 0), COALESCE(SUM(successes), 0)
		FROM counts WHERE `+where, args...).Scan(&c.Users, &c.Exposures, &c.Errors, &c.Successes)
	return c, err
}

// Move records m on f and sets f's rung to m.To. A roll back or a turn off
// starts a new epoch and marks f fallen; a person's widen clears fallen.
// It refuses when f's rung is no longer m.From, so two moves can't race.
func (s *Store) Move(ctx context.Context, f Flag, m Move) (Flag, error) {
	at := s.now().UTC()
	err := s.tx(ctx, func(tx *sql.Tx) error {
		epoch, fallen := f.Epoch, f.Fallen
		switch m.Kind {
		case RolledBack, TurnedOff:
			epoch, fallen = epoch+1, true
		case Widened:
			fallen = false
		}
		res, err := tx.ExecContext(ctx, `UPDATE flags SET rung = ?, epoch = ?, fallen = ?, changed = ? WHERE key = ? AND rung = ? AND epoch = ?`,
			m.To, epoch, fallen, at.Format(time.RFC3339Nano), f.Key, m.From, f.Epoch)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return fmt.Errorf("%s moved while this was decided; try again", f.Key)
		}
		return addMove(ctx, tx, f.Key, at, m)
	})
	if err != nil {
		return Flag{}, err
	}
	return s.Flag(ctx, f.Key)
}

// Moves reads the moves of the flag keyed key, oldest first.
func (s *Store) Moves(ctx context.Context, key string) ([]Move, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT at, kind, rung_from, rung_to, by, why FROM moves WHERE key = ? ORDER BY id`, key)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Move
	for rows.Next() {
		var m Move
		var at string
		if err := rows.Scan(&at, &m.Kind, &m.From, &m.To, &m.By, &m.Why); err != nil {
			return nil, err
		}
		m.At, _ = time.Parse(time.RFC3339Nano, at)
		out = append(out, m)
	}
	return out, rows.Err()
}

func addMove(ctx context.Context, tx *sql.Tx, key string, at time.Time, m Move) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO moves (key, at, kind, rung_from, rung_to, by, why) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		key, at.Format(time.RFC3339Nano), m.Kind, m.From, m.To, m.By, m.Why)
	return err
}

func (s *Store) tx(ctx context.Context, f func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := f(tx); err != nil {
		return errors.Join(err, tx.Rollback())
	}
	return tx.Commit()
}
