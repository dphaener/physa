package binding

import (
	"bytes"
	"errors"
	"reflect"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// place is where a key is in the file, both from 1, or zero when the library
// does not say.
type place struct{ line, column int }

// keep records where e is as name's place, unless name already has one: a key
// written more than once is named at its first line.
func keep(places map[string]place, name string, e toml.DecodeError) {
	if _, ok := places[name]; !ok {
		line, column := e.Position()
		places[name] = place{line, column}
	}
}

// placesIn finds every key directly inside table, the value of doc's key name,
// as written. tops is what the whole file leaves unmatched.
//
// It decodes the file strictly with name as an empty struct, which leaves
// every key inside name unmatched. An exactly named field wins over one that
// differs only in case, so each such key of the file gets a field of its own,
// which takes anything and keeps it out of name. The other top-level keys are
// unmatched too, and are told apart by their places.
func placesIn(data []byte, doc map[string]any, name string, table map[string]any, tops []toml.DecodeError) (map[string]place, error) {
	var fields []reflect.StructField
	for key := range doc {
		if !strings.EqualFold(key, name) {
			continue
		}
		typ := reflect.TypeFor[any]()
		if key == name {
			typ = reflect.TypeFor[struct{}]()
		}
		fields = append(fields, reflect.StructField{
			Name: "F" + strconv.Itoa(len(fields)),
			Type: typ,
			Tag:  reflect.StructTag("toml:" + strconv.Quote(key)),
		})
	}
	entries, err := unmatched(data, reflect.New(reflect.StructOf(fields)).Interface())
	if err != nil {
		return nil, err
	}
	outside := map[place]bool{}
	for _, e := range tops {
		if k := e.Key(); len(k) > 0 && k[0] != name {
			line, column := e.Position()
			outside[place{line, column}] = true
		}
	}
	// The library leaves the table's name out of every key in an inline table
	// (strt, where elsewhere it is run.strt), so either all of them have it or
	// none do.
	var inside []toml.DecodeError
	named := true
	for _, e := range entries {
		line, column := e.Position()
		k := e.Key()
		if len(k) == 0 || outside[place{line, column}] {
			continue
		}
		inside = append(inside, e)
		if len(k) < 2 || k[0] != name {
			named = false
		} else if _, ok := table[k[1]]; !ok {
			named = false
		}
	}
	places := map[string]place{}
	for _, e := range inside {
		if k := e.Key(); named {
			keep(places, k[1], e)
		} else {
			keep(places, k[0], e)
		}
	}
	return places, nil
}

// unmatched decodes data into v strictly and returns an entry for each key of
// the file that v has no field for. It names a table, not what is inside it.
func unmatched(data []byte, v any) ([]toml.DecodeError, error) {
	err := toml.NewDecoder(bytes.NewReader(data)).DisallowUnknownFields().Decode(v)
	var sme *toml.StrictMissingError
	if errors.As(err, &sme) {
		return sme.Errors, nil
	}
	return nil, err
}
