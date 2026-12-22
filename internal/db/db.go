// Package db is the PostgreSQL access: one pool and a few generic helpers over
// the entities of internal/models.
package db

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"net/url"
	"os"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"cwcloud-api/internal/py"
)

// Pool is the shared connections pool, set by Connect.
var Pool *pgxpool.Pool

// Querier is implemented by the pool and by a transaction.
type Querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Entity is a table of internal/models.
type Entity interface{ TableName() string }

// URL is the connection string built from the POSTGRES_* variables.
func URL() string {
	u := url.URL{
		Scheme: "postgresql",
		User:   url.UserPassword(os.Getenv("POSTGRES_USER"), os.Getenv("POSTGRES_PASSWORD")),
		Host:   net.JoinHostPort(os.Getenv("POSTGRES_HOST"), strconv.Itoa(py.EnvInt("POSTGRES_PORT", 5432))),
		Path:   "/" + os.Getenv("POSTGRES_DB"),
	}
	return u.String()
}

// Connect opens the pool. It doesn't wait for the database.
func Connect(ctx context.Context) error {
	cfg, err := pgxpool.ParseConfig(URL())
	if err != nil {
		// never the URL, which holds the password
		return errors.New("db: invalid POSTGRES_* settings")
	}
	cfg.MaxConns = int32(min(max(py.EnvInt("POSTGRES_SIZE_POOL", 30)+py.EnvInt("POSTGRES_MAX_OVERFLOW", 10), 1), math.MaxInt32))
	cfg.MaxConnLifetime = time.Duration(py.EnvInt("POSTGRES_POOL_RECYCLE", 1800)) * time.Second
	cfg.ConnConfig.ConnectTimeout = time.Duration(py.EnvInt("POSTGRES_POOL_TIMEOUT", 30)) * time.Second
	Pool, err = pgxpool.NewWithConfig(ctx, cfg)
	return err
}

type txKey struct{}

// Q is the transaction of the context, or the pool.
func Q(ctx context.Context) Querier {
	if tx, ok := ctx.Value(txKey{}).(pgx.Tx); ok {
		return tx
	}
	return Pool
}

// InTx runs fn in a transaction: the helpers called with its context use it.
func InTx(ctx context.Context, fn func(ctx context.Context) error) error {
	return pgx.BeginFunc(ctx, Q(ctx).(interface {
		Begin(ctx context.Context) (pgx.Tx, error)
	}), func(tx pgx.Tx) error { return fn(context.WithValue(ctx, txKey{}, tx)) })
}

type column struct {
	name  string
	index int
	pk    bool
}

type meta struct {
	table string
	cols  []column
	list  string
}

var metas sync.Map

func metaOf[T Entity]() *meta {
	var zero T
	t := reflect.TypeOf(zero)
	if m, ok := metas.Load(t); ok {
		return m.(*meta)
	}
	m := &meta{table: zero.TableName()}
	names := []string{}
	for i := range t.NumField() {
		name, opts, _ := strings.Cut(t.Field(i).Tag.Get("db"), ",")
		if name == "" || name == "-" {
			continue
		}
		m.cols = append(m.cols, column{name: name, index: i, pk: opts == "pk"})
		names = append(names, m.table+`."`+name+`"`)
	}
	m.list = strings.Join(names, ", ")
	metas.Store(t, m)
	return m
}

func (m *meta) targets(rv reflect.Value) []any {
	t := make([]any, len(m.cols))
	for i, c := range m.cols {
		t[i] = rv.Field(c.index).Addr().Interface()
	}
	return t
}

// List runs SELECT <columns> FROM <table> <suffix>: the suffix is everything
// after the table ("WHERE user_id = $1 ORDER BY id DESC"). Never nil.
func List[T Entity](ctx context.Context, suffix string, args ...any) ([]*T, error) {
	m := metaOf[T]()
	rows, err := Q(ctx).Query(ctx, "SELECT "+m.list+" FROM "+m.table+" "+suffix, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*T{}
	for rows.Next() {
		v := new(T)
		if err := rows.Scan(m.targets(reflect.ValueOf(v).Elem())...); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// First is the first row, nil (without error) when there's none.
func First[T Entity](ctx context.Context, suffix string, args ...any) (*T, error) {
	l, err := List[T](ctx, suffix+" LIMIT 1", args...)
	if err != nil || len(l) == 0 {
		return nil, err
	}
	return l[0], nil
}

// Count is the number of rows.
func Count[T Entity](ctx context.Context, suffix string, args ...any) (int64, error) {
	var n int64
	err := Q(ctx).QueryRow(ctx, "SELECT count(*) FROM "+metaOf[T]().table+" "+suffix, args...).Scan(&n)
	return n, err
}

// Insert adds the row then reloads it: the generated id and the defaults of the
// database are filled in. A zero primary key and the nil columns are left out.
func Insert[T Entity](ctx context.Context, v *T) error {
	m := metaOf[T]()
	rv := reflect.ValueOf(v).Elem()
	names, holders, args := []string{}, []string{}, []any{}
	for _, c := range m.cols {
		f := rv.Field(c.index)
		if (c.pk && f.IsZero()) || isNull(f) {
			continue
		}
		args = append(args, f.Interface())
		names = append(names, `"`+c.name+`"`)
		holders = append(holders, "$"+strconv.Itoa(len(args)))
	}
	sql := "INSERT INTO " + m.table + " (" + strings.Join(names, ", ") + ") VALUES (" + strings.Join(holders, ", ") + ") RETURNING " + m.list
	if len(names) == 0 {
		sql = "INSERT INTO " + m.table + " DEFAULT VALUES RETURNING " + m.list
	}
	return Q(ctx).QueryRow(ctx, sql, args...).Scan(m.targets(rv)...)
}

func isNull(f reflect.Value) bool {
	switch f.Kind() {
	case reflect.Pointer, reflect.Slice:
		return f.IsNil()
	case reflect.Struct:
		if u, ok := f.Interface().(interface{ Unwrap() any }); ok {
			return u.Unwrap() == nil
		}
	}
	return false
}

// Save updates every column of the row, found by its primary key.
func Save[T Entity](ctx context.Context, v *T) error {
	m := metaOf[T]()
	rv := reflect.ValueOf(v).Elem()
	set, where, args := []string{}, []string{}, []any{}
	for _, c := range m.cols {
		args = append(args, rv.Field(c.index).Interface())
		eq := fmt.Sprintf(`"%s" = $%d`, c.name, len(args))
		if c.pk {
			where = append(where, eq)
		} else {
			set = append(set, eq)
		}
	}
	_, err := Q(ctx).Exec(ctx, "UPDATE "+m.table+" SET "+strings.Join(set, ", ")+" WHERE "+strings.Join(where, " AND "), args...)
	return err
}

// Update sets the given columns. In where, $1... are args: the values to set are
// numbered after them.
func Update[T Entity](ctx context.Context, set py.Dict, where string, args ...any) (int64, error) {
	m := metaOf[T]()
	known := map[string]bool{}
	for _, c := range m.cols {
		known[c.name] = true
	}
	names := make([]string, 0, len(set))
	for k := range set {
		if !known[k] {
			return 0, fmt.Errorf("db: %s has no column %s", m.table, k)
		}
		names = append(names, k)
	}
	sort.Strings(names)
	all := append([]any{}, args...)
	parts := []string{}
	for _, k := range names {
		all = append(all, set[k])
		parts = append(parts, fmt.Sprintf(`"%s" = $%d`, k, len(all)))
	}
	tag, err := Q(ctx).Exec(ctx, "UPDATE "+m.table+" SET "+strings.Join(parts, ", ")+" "+where, all...)
	return tag.RowsAffected(), err
}

// Delete removes the matching rows. The where clause is mandatory.
func Delete[T Entity](ctx context.Context, where string, args ...any) (int64, error) {
	if !strings.HasPrefix(strings.ToUpper(strings.TrimSpace(where)), "WHERE ") {
		return 0, errors.New("db: Delete needs a WHERE clause")
	}
	tag, err := Q(ctx).Exec(ctx, "DELETE FROM "+metaOf[T]().table+" "+where, args...)
	return tag.RowsAffected(), err
}

// Exec runs a statement and returns the number of affected rows.
func Exec(ctx context.Context, sql string, args ...any) (int64, error) {
	tag, err := Q(ctx).Exec(ctx, sql, args...)
	return tag.RowsAffected(), err
}

// Scalar is the first column of the first row, the zero value when there's none
// or when it's NULL.
func Scalar[V any](ctx context.Context, sql string, args ...any) (V, error) {
	var v *V
	err := Q(ctx).QueryRow(ctx, sql, args...).Scan(&v)
	if errors.Is(err, pgx.ErrNoRows) {
		err = nil
	}
	return py.Val(v), err
}

// Rows runs any query: one Dict per row (int64, float64, string, bool, []byte,
// time.Time and the decoded jsonb values). Never nil.
func Rows(ctx context.Context, sql string, args ...any) ([]py.Dict, error) {
	rows, err := Q(ctx).Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []py.Dict{}
	for rows.Next() {
		d := py.Dict{}
		raw := rows.RawValues()
		vals, err := rows.Values()
		if err != nil {
			return nil, err
		}
		for i, f := range rows.FieldDescriptions() {
			d[f.Name], err = plain(vals[i], f.DataTypeOID, raw[i])
			if err != nil {
				return nil, err
			}
		}
		out = append(out, d)
	}
	return out, rows.Err()
}
