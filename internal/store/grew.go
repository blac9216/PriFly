package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"modernc.org/sqlite"
	lib "modernc.org/sqlite/lib"
)

// ErrDiffers says that a database holds something else than an earlier image of it and what was committed since.
var ErrDiffers = errors.New("a row differs that no later command wrote")

// what the commands after the old image wrote.
const (
	since   = "(SELECT coalesce(max(sequence), 0) FROM old.application_transaction)"
	written = " IN (SELECT record_id, revision FROM main.record_revision WHERE application_sequence > " + since + ")"
	touched = " IN (SELECT record_id FROM main.record_revision WHERE application_sequence > " + since + ")"
)

// Grew compares every row of the database at path with its earlier image at old. Only what the commands after that image
// wrote may differ: their own rows, and those of the records that they wrote, at the revisions that they gave them.
// Litestream's own tables don't count. It leaves both files as they were.
func Grew(ctx context.Context, old, path string) error {
	err := grew(ctx, old, path)
	if e := (*sqlite.Error)(nil); errors.As(err, &e) && slices.Contains([]int{lib.SQLITE_CORRUPT, lib.SQLITE_NOTADB}, e.Code()&0xff) {
		return fmt.Errorf("%w: %w", ErrDiffers, err)
	}
	return err
}

func grew(ctx context.Context, old, path string) error {
	p, err := approved()
	if err != nil {
		return err
	}
	db, err := p.connect(path, "rw&_pragma=query_only(1)", "wal")
	if err != nil {
		return err
	}
	defer db.Close()
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "ATTACH ? AS old", old); err != nil {
		return err
	}
	var had, has int
	if err := conn.QueryRowContext(ctx, "SELECT (SELECT count(*) FROM old.schema_migration), (SELECT count(*) FROM main.schema_migration)").Scan(&had, &has); err != nil {
		return err
	}
	if has > had {
		return fmt.Errorf("the image has %d migrations, and the one before it %d", has, had)
	}
	return differ(ctx, conn, had)
}

func differ(ctx context.Context, conn *sql.Conn, migrations int) error {
	const layout = `SELECT name, coalesce(sql, '') FROM %s.sqlite_schema WHERE name NOT LIKE '\_litestream\_%%' ESCAPE '\'`
	for _, q := range [][2]string{{"main", "old"}, {"old", "main"}} {
		if names, err := texts(ctx, conn, "SELECT name FROM ("+fmt.Sprintf(layout, q[0])+" EXCEPT "+fmt.Sprintf(layout, q[1])+")"); err != nil {
			return err
		} else if len(names) > 0 {
			return fmt.Errorf("%w: %q in the layout", ErrDiffers, names)
		}
	}
	tables, err := texts(ctx, conn, `SELECT name FROM main.sqlite_schema WHERE type = 'table' AND name NOT LIKE 'sqlite\_%' ESCAPE '\' AND name NOT LIKE '\_litestream\_%' ESCAPE '\'`)
	if err != nil {
		return err
	}
	owners := map[string]string{}
	for _, k := range recordKinds {
		for _, l := range k.links {
			owners[l.table] = l.owner
		}
	}
	// A table of another shape than these takes no new row, and saving would stop at its first one. TestADamagedRowIsNoticed
	// finds that, and asks for a row of each table.
	for _, t := range tables {
		names, err := texts(ctx, conn, "SELECT name FROM pragma_table_info(?)", t)
		if err != nil {
			return err
		}
		has := func(name string) bool { return slices.Contains(names, name) }
		added, gone := "0", "0" // which rows may be new, and which may be gone or changed
		switch owner := owners[t]; {
		case has("id") && has("revision"):
			added, gone = "(id, revision)"+written, "id"+touched
		case owner != "":
			added, gone = owner+touched, owner+touched
		case has("application_sequence"):
			added = "application_sequence > " + since
		case has("record_id"):
			added = "(record_id, revision)" + written
		case t == "application_transaction":
			added = "sequence > " + since
		case t == "record_content" || t == "artifact_blob":
			added = "1" // whatever is new there is named by what it holds
			if err := digests(ctx, conn, t); err != nil {
				return err
			}
		case t == "schema_migration":
			added = fmt.Sprintf("id IN (SELECT id FROM main.schema_migration ORDER BY id LIMIT -1 OFFSET %d)", migrations)
		}
		for _, q := range [][3]string{{"main", "old", added}, {"old", "main", gone}} {
			var n int
			if err := conn.QueryRowContext(ctx, fmt.Sprintf("SELECT count(*) FROM (SELECT * FROM %s.%q EXCEPT SELECT * FROM %s.%[2]q) WHERE (%[4]s) IS NOT TRUE", q[0], t, q[1], q[2])).Scan(&n); err != nil {
				return fmt.Errorf("table %s: %w", t, err)
			} else if n > 0 {
				return fmt.Errorf("%w: %d in table %s", ErrDiffers, n, t)
			}
		}
	}
	return nil
}

// digests checks the names of what is new in a table whose rows are named by what they hold.
func digests(ctx context.Context, conn *sql.Conn, table string) error {
	rows, err := conn.QueryContext(ctx, fmt.Sprintf("SELECT digest, bytes FROM main.%q WHERE digest NOT IN (SELECT digest FROM old.%[1]q)", table))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		var b []byte
		if err := rows.Scan(&name, &b); err != nil {
			return err
		} else if digestOf(b) != name {
			return fmt.Errorf("%w: %s in table %s is not what its name says", ErrDiffers, name, table)
		}
	}
	return rows.Err()
}

func texts(ctx context.Context, conn *sql.Conn, query string, args ...any) (out []string, err error) {
	rows, err := conn.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}
