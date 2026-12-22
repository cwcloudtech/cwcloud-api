package models

import (
	"reflect"
	"strings"

	"cwcloud-api/internal/py"
)

// Alchemy is the entity as an object holding only its plain JSON columns: the
// uuid, date, timestamp and bytea ones are left out, which is what the clients
// of these endpoints have always received.
func Alchemy(entity any) py.Dict {
	rv := reflect.Indirect(reflect.ValueOf(entity))
	if !rv.IsValid() {
		return nil
	}
	d := py.Dict{}
	t := rv.Type()
	for i := range t.NumField() {
		name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
		if name == "" || name == "-" {
			continue
		}
		v := py.Deref(rv.Field(i).Interface())
		switch x := v.(type) {
		case UUID, Time, TimeTZ, Date, []byte:
			// a NULL one is a None, which is serializable
			_ = x
			continue
		case JSON:
			v = x.V
		}
		d[name] = v
	}
	return d
}

// AlchemyList is Alchemy for each entity: an empty list, never nil.
func AlchemyList[T any](entities []*T) []any {
	l := make([]any, 0, len(entities))
	for _, e := range entities {
		l = append(l, Alchemy(e))
	}
	return l
}

// Columns are all the columns of the entity, sorted by name, dates and uuids
// included: an entity returned as it is by an endpoint.
func Columns(entity any) py.Dict {
	rv := reflect.Indirect(reflect.ValueOf(entity))
	if !rv.IsValid() {
		return nil
	}
	d := py.Dict{}
	t := rv.Type()
	for i := range t.NumField() {
		if name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ","); name != "" && name != "-" {
			d[name] = rv.Field(i).Interface()
		}
	}
	return d
}
