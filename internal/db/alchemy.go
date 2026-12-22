package db

import (
	"context"

	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
)

// relation is a relationship of an entity. It shows up in the JSON form of the entity
// only when there's nothing behind it: an empty list for the children, a null for the
// parent. The clients have always received it this way.
type relation struct {
	key, table string
	// column is the foreign key: in the table of the children, or in the entity.
	column string
	many   bool
}

func parent(key, table, column string) relation {
	return relation{key: key, table: table, column: column}
}

func children(key, table, column string) relation {
	return relation{key: key, table: table, column: column, many: true}
}

var (
	owner     = parent("user", `"user"`, "user_id")
	relations = map[string][]relation{
		models.User{}.TableName(): {
			children("projects", "project", "userid"), children("instances", "instance", "user_id"),
			children("buckets", "bucket", "user_id"), children("registries", "registry", "user_id"),
			children("api_keys", "api_keys", "user_id"), children("support_ticket", "support_ticket", "user_id"),
			children("support_ticket_logs", "support_change_status_log", "user_id"),
		},
		models.Instance{}.TableName(): {
			owner, parent("environment", "environment", "environment_id"), parent("project", "project", "project_id"),
		},
		models.Project{}.TableName():          {parent("user", `"user"`, "userid"), children("instances", "instance", "project_id")},
		models.Environment{}.TableName():      {children("instances", "instance", "environment_id")},
		models.Bucket{}.TableName():           {owner},
		models.Registry{}.TableName():         {owner},
		models.ApiKeys{}.TableName():          {owner},
		models.SupportTicket{}.TableName():    {owner},
		models.SupportTicketLog{}.TableName(): {owner},
	}
)

// Alchemy is models.Alchemy with the empty relationships of the entity: use it for
// every entity answered as an object. nil for nil.
func Alchemy[T Entity](ctx context.Context, e *T) (py.Dict, error) {
	if e == nil {
		return nil, nil
	}
	l, err := AlchemyList(ctx, []*T{e})
	if err != nil {
		return nil, err
	}
	return l[0].(py.Dict), nil
}

// AlchemyList is Alchemy for a list, with one query by relationship. Never nil.
func AlchemyList[T Entity](ctx context.Context, entities []*T) ([]any, error) {
	out := models.AlchemyList(entities)
	if len(out) == 0 {
		return out, nil
	}
	var zero T
	for _, r := range relations[zero.TableName()] {
		from, column := r.column, "id"
		if r.many {
			from, column = "id", r.column
		}
		// the uuids aren't in the object: the key is read from the entity
		keys, ids := make([]string, len(entities)), []string{}
		for i, e := range entities {
			if k := py.Deref(models.Columns(e)[from]); k != nil {
				keys[i] = py.Str(k)
				ids = append(ids, keys[i])
			}
		}
		// the names are those of the relations above, never an input
		rows, err := Rows(ctx, "SELECT DISTINCT "+column+"::text AS id FROM "+r.table+
			" WHERE "+column+" = ANY($1::text[]::bigint[])", ids)
		if err != nil {
			return nil, err
		}
		found := map[string]bool{}
		for _, row := range rows {
			found[py.Str(row["id"])] = true
		}
		for i, d := range out {
			switch {
			case found[keys[i]]:
			case r.many:
				d.(py.Dict)[r.key] = []any{}
			default:
				d.(py.Dict)[r.key] = nil
			}
		}
	}
	return out, nil
}
