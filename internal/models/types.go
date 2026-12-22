package models

import (
	"database/sql/driver"
	"fmt"
	"time"

	"cwcloud-api/internal/py"
)

// UUID is an uuid column, in its text form.
type UUID string

func (u UUID) String() string { return string(u) }

// Scan implements sql.Scanner.
func (u *UUID) Scan(src any) error {
	switch v := src.(type) {
	case string:
		*u = UUID(v)
	case []byte:
		*u = UUID(v)
	case [16]byte:
		*u = UUID(fmt.Sprintf("%x-%x-%x-%x-%x", v[0:4], v[4:6], v[6:8], v[8:10], v[10:]))
	default:
		return fmt.Errorf("cannot scan %T into a UUID", src)
	}
	return nil
}

// Value implements driver.Valuer.
func (u UUID) Value() (driver.Value, error) { return string(u), nil }

// JSON is a jsonb column. V is nil for the SQL NULL (and for a JSON null).
type JSON struct{ V any }

// Unwrap is the decoded value.
func (j JSON) Unwrap() any { return j.V }

// Dict is the value as an object, nil when it isn't one.
func (j JSON) Dict() py.Dict { return py.AsDict(j.V) }

// List is the value as an array, nil when it isn't one.
func (j JSON) List() []any { return py.AsList(j.V) }

// Scan implements sql.Scanner.
func (j *JSON) Scan(src any) error {
	var b []byte
	switch v := src.(type) {
	case nil:
		j.V = nil
		return nil
	case string:
		b = []byte(v)
	case []byte:
		b = v
	default:
		return fmt.Errorf("cannot scan %T into JSON", src)
	}
	v, err := py.Decode(b)
	j.V = v
	return err
}

// Value implements driver.Valuer.
func (j JSON) Value() (driver.Value, error) {
	if j.V == nil {
		return nil, nil
	}
	b, err := py.JSON(j.V)
	return string(b), err
}

// Time is a "timestamp without time zone" column.
type Time struct{ time.Time }

// Now is the current time, as datetime.now().
func Now() Time { return Time{time.Now()} }

func (t Time) String() string { return py.Str(t.Time) }

// MarshalText is isoformat(), without any time zone.
func (t Time) MarshalText() ([]byte, error) { return []byte(py.ISO(t.Time)), nil }

// Scan implements sql.Scanner.
func (t *Time) Scan(src any) error {
	v, ok := src.(time.Time)
	if !ok {
		return fmt.Errorf("cannot scan %T into a Time", src)
	}
	// the wall clock of the column, in the local zone
	t.Time = time.Date(v.Year(), v.Month(), v.Day(), v.Hour(), v.Minute(), v.Second(), v.Nanosecond(), time.Local)
	return nil
}

// Value implements driver.Valuer.
func (t Time) Value() (driver.Value, error) {
	return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond()/1000*1000, time.UTC), nil
}

// TimeTZ is a "timestamp with time zone" column.
type TimeTZ struct{ time.Time }

func (t TimeTZ) String() string { return py.Str(t.Time) + t.Format("-07:00") }

// MarshalText is isoformat(), with the time zone.
func (t TimeTZ) MarshalText() ([]byte, error) { return []byte(py.ISOTZ(t.Time)), nil }

// Scan implements sql.Scanner.
func (t *TimeTZ) Scan(src any) error {
	v, ok := src.(time.Time)
	if !ok {
		return fmt.Errorf("cannot scan %T into a TimeTZ", src)
	}
	t.Time = v.Local()
	return nil
}

// Value implements driver.Valuer.
func (t TimeTZ) Value() (driver.Value, error) { return t.Time, nil }

// Date is a date column.
type Date struct{ time.Time }

func (d Date) String() string { return d.Format("2006-01-02") }

// MarshalText is date.isoformat().
func (d Date) MarshalText() ([]byte, error) { return []byte(d.String()), nil }

// Scan implements sql.Scanner.
func (d *Date) Scan(src any) error {
	v, ok := src.(time.Time)
	if !ok {
		return fmt.Errorf("cannot scan %T into a Date", src)
	}
	d.Time = v
	return nil
}

// Value implements driver.Valuer.
func (d Date) Value() (driver.Value, error) {
	return time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, time.UTC), nil
}
