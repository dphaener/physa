package walkrun

import (
	"fmt"

	"github.com/dphaener/physa/internal/areas"
	"github.com/dphaener/physa/internal/walk"
)

// collect reads the areas in stored order, a split area's parts right after
// it and never in the order sessions ended or runs walked them, into res and
// the record. A name an earlier area took gets the next free number. The
// record's sessions are every area's, in the same order.
func collect(list []keptArea, res *Result) walk.Record {
	rec := walk.Record{Capabilities: []walk.CapabilityRecord{}, Shared: []walk.SharedRecord{}, Splits: []walk.SplitRecord{}, Renamed: []walk.Rename{}, Sessions: []string{}}
	taken := map[string]bool{}
	one := func(name, parent string, parts []keptPart, p prints) {
		ar := AreaResult{Name: name, Parent: parent, Capabilities: []string{}, Parts: []string{}}
		var split []areas.AreaRecord
		for _, part := range parts {
			ar.Parts, split = append(ar.Parts, part.Name), append(split, part.AreaRecord)
		}
		if len(split) > 0 {
			rec.Splits = append(rec.Splits, walk.SplitRecord{Area: name, Parts: split})
		}
		for _, c := range p.Capabilities {
			from := c.Name
			for n := 2; taken[c.Name]; n++ {
				c.Name = fmt.Sprintf("%s-%d", from, n)
			}
			if taken[c.Name] = true; c.Name != from {
				rec.Renamed = append(rec.Renamed, walk.Rename{Area: name, From: from, To: c.Name})
			}
			rec.Capabilities = append(rec.Capabilities, c)
			ar.Capabilities, ar.Owned = append(ar.Capabilities, c.Name), ar.Owned+len(c.Sources)
		}
		for _, s := range p.Shared {
			rec.Shared, ar.Shared = append(rec.Shared, s), ar.Shared+1
		}
		res.Areas = append(res.Areas, ar)
		res.Capabilities, res.Owned, res.Shared = res.Capabilities+len(ar.Capabilities), res.Owned+ar.Owned, res.Shared+ar.Shared
	}
	for _, k := range list {
		one(k.Name, "", k.Parts, k.prints)
		for _, part := range k.Parts {
			one(part.Name, k.Name, nil, part.prints)
		}
		res.FixRounds += k.FixRounds
		rec.Sessions = append(rec.Sessions, k.Sessions...)
	}
	res.Renamed = rec.Renamed
	return rec
}
