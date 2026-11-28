package store

import (
	"errors"
	"strings"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// NoSuchTable reports whether err is the SQLite driver's error for a query
// naming a table the store does not have, as a store from before a migration
// added it does.
//
// Text is the only way to tell. The driver, modernc.org/sqlite v1.59.0
// (go.mod), gives no sentinel, type or code for a missing table: it arrives
// as the generic SQLITE_ERROR, told apart only by SQLite's own message "no
// such table: <name>". This is the one place allowed to read an error's text
// (the map's rule match-errors), so a driver upgrade has one line to check.
func NoSuchTable(err error) bool {
	var e *sqlite.Error
	return errors.As(err, &e) && e.Code() == sqlite3.SQLITE_ERROR &&
		strings.Contains(e.Error(), "no such table")
}
