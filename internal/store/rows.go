package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
)

// SameRows says where the tables of two images first differ in a row. Litestream's own tables don't count.
func (v *View) SameRows(ctx context.Context, o *View) error {
	const list = `SELECT name, (SELECT group_concat(cid + 1) FROM pragma_table_info(s.name)) FROM sqlite_schema s
		WHERE type = 'table' AND name NOT LIKE 'sqlite\_%' ESCAPE '\' AND name NOT LIKE '\_litestream\_%' ESCAPE '\' ORDER BY name`
	var tables [][]any
	if err := same(ctx, v, o, list, func(row []any) { tables = append(tables, row) }); err != nil {
		return fmt.Errorf("the tables: %w", err)
	}
	for _, t := range tables {
		if err := same(ctx, v, o, fmt.Sprintf("SELECT * FROM %q ORDER BY %s", t[0], t[1]), func([]any) {}); err != nil {
			return fmt.Errorf("table %s: %w", t[0], err)
		}
	}
	return nil
}

// same runs a query on both, and compares row by row.
func same(ctx context.Context, v, o *View, query string, each func(row []any)) error {
	a, err := v.db.QueryContext(ctx, query)
	if err != nil {
		return err
	}
	defer a.Close()
	b, err := o.db.QueryContext(ctx, query)
	if err != nil {
		return err
	}
	defer b.Close()
	for n := 1; ; n++ {
		x, err := scanned(a)
		y, e := scanned(b)
		if err := errors.Join(err, e); err != nil {
			return err
		} else if !reflect.DeepEqual(x, y) {
			return fmt.Errorf("row %d is not the same", n)
		} else if x == nil {
			return nil
		}
		each(x)
	}
}

// scanned is nil after the last row.
func scanned(r *sql.Rows) ([]any, error) {
	names, err := r.Columns()
	if err != nil || !r.Next() {
		return nil, errors.Join(err, r.Err())
	}
	row, to := make([]any, len(names)), make([]any, len(names))
	for i := range row {
		to[i] = &row[i]
	}
	return row, r.Scan(to...)
}
