package walk

import (
	"context"
	"encoding/json"

	"github.com/dphaener/physa/internal/areas"
	"github.com/dphaener/physa/internal/initrecord"
)

// Record is the body init's record keeps for the walk, read back with Load.
// Its file paths are init's own and never reach the map.
type Record struct {
	Capabilities []CapabilityRecord `json:"capabilities"`
	Shared       []SharedRecord     `json:"shared"`
	Splits       []SplitRecord      `json:"splits"`
	Renamed      []Rename           `json:"renamed"`
	Sessions     []string           `json:"sessions"`
}

// CapabilityRecord is a capability with its footprint, its area and, when
// that area is a part, the area it was split from.
type CapabilityRecord struct {
	Capability
	Area   string `json:"area"`
	Parent string `json:"parent"`
	// Entries are the test, doc and other paths as the session wrote them,
	// folders keeping their trailing slash; empty in an older stored walk.
	Entries Entries `json:"entries,omitempty"`
}

// Entries are the paths a footprint names for one kind of file, as written.
type Entries struct {
	Tests []string `json:"tests,omitempty"`
	Docs  []string `json:"docs,omitempty"`
	Other []string `json:"other,omitempty"`
}

// SharedRecord is a source file no capability owns, with its area.
type SharedRecord struct {
	Shared
	Area string `json:"area"`
}

// SplitRecord is an area a session split, with the parts walked in its place.
type SplitRecord struct {
	Area  string             `json:"area"`
	Parts []areas.AreaRecord `json:"parts"`
}

// Rename is a name an earlier area took: Area's From is kept as To.
type Rename struct {
	Area string `json:"area"`
	From string `json:"from"`
	To   string `json:"to"`
}

// Load reads the stored walk and decodes its body, false when none exists.
func Load(ctx context.Context, st *initrecord.Store) (Record, bool, error) {
	var r Record
	w, ok, err := st.Walk(ctx)
	if err == nil && ok {
		err = json.Unmarshal(w.Body, &r)
	}
	return r, ok && err == nil, err
}
