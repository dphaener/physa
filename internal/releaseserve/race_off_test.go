//go:build !race

package releaseserve

// raceEnabled is true under -race, where the pure-Go SQLite driver runs too slowly for the long climb.
const raceEnabled = false
