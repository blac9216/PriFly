package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
)

// OpenImage opens a database file that was put together from its replica, after every check that needs no other file:
// SQLite's integrity with every row's own rules, the foreign keys, and those that Open makes. It leaves the file as it
// was, and nothing beside it once closed. It refuses a journal beside the file, whose pages SQLite would read
// too. The file must not change while it is open.
func OpenImage(ctx context.Context, path string) (*View, error) {
	p, err := approved()
	if err != nil {
		return nil, err
	}
	return p.openImage(ctx, path)
}

func (p profile) openImage(ctx context.Context, path string) (_ *View, err error) {
	defer func() {
		if err != nil {
			err = fmt.Errorf("open image %q: %w", path, err)
		}
	}()
	for _, name := range []string{path + "-wal", path + "-journal"} {
		if f, err := os.Lstat(name); err == nil && f.Size() > 0 { // an empty one is what a check that was killed leaves
			return nil, fmt.Errorf("%s is beside it", name)
		} else if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	// On a read-only connection SQLite's integrity check leaves out the CHECK rules, so this one may write but doesn't.
	db, err := p.connect(path, "rw&_pragma=query_only(1)", "wal")
	if err != nil {
		return nil, err
	}
	v := &View{db: db, path: path}
	err = sound(ctx, db)
	if err == nil {
		err = errors.Join(p.checkDriver(), p.checkContents(ctx, db, &v.factory))
	}
	if err == nil {
		err = db.QueryRowContext(ctx, "SELECT coalesce(max(sequence), 0) FROM application_transaction").Scan(&v.sequence)
	}
	if err != nil {
		return nil, errors.Join(err, db.Close())
	}
	return v, nil
}

// Close closes the file and leaves it there.
func (v *View) Close() error { return v.db.Close() }

// sound is SQLite's integrity check with every row's own rules, and the links between rows.
func sound(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) error {
	var integrity string
	var broken int
	err := db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&integrity)
	if err == nil && integrity != "ok" {
		err = fmt.Errorf("integrity check: %s", integrity)
	}
	if err == nil {
		err = db.QueryRowContext(ctx, "SELECT count(*) FROM pragma_foreign_key_check").Scan(&broken)
	}
	if err == nil && broken > 0 {
		err = fmt.Errorf("%d rows name others that are not there", broken)
	}
	return err
}
