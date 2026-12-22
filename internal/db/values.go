package db

import (
	"fmt"

	"github.com/jackc/pgx/v5/pgtype"

	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
)

// plain converts a value decoded by pgx to the types of the rest of the code.
func plain(v any, oid uint32, raw []byte) (any, error) {
	if v == nil {
		return nil, nil
	}
	switch oid {
	case pgtype.JSONBOID, pgtype.JSONOID:
		// decoded again: pgx turns the integers into floats. The binary form of
		// a jsonb starts with its version (1).
		if len(raw) > 0 && raw[0] == 1 {
			raw = raw[1:]
		}
		return py.Decode(raw)
	case pgtype.UUIDOID:
		var u models.UUID
		err := u.Scan(v)
		return u, err
	}
	switch t := v.(type) {
	case int16:
		return int64(t), nil
	case int32:
		return int64(t), nil
	case int:
		return int64(t), nil
	case float32:
		return float64(t), nil
	case pgtype.Numeric:
		f, err := t.Float64Value()
		return f.Float64, err
	case fmt.Stringer:
		return v, nil
	}
	return v, nil
}
