package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"runtime/debug"
	"strings"
	"time"

	"modernc.org/sqlite"
)

// busyTimeout is how long a connection waits for another's lock: P4's bounded wait, at the value
// that the storage qualification measured.
const busyTimeout = 10 * time.Second

// The qualified tuple (P4): the driver's module version, and the SQLite it carries.
const (
	driverModule  = "modernc.org/sqlite"
	driverVersion = "v1.64.0"
	sqliteVersion = "3.54.1"
)

// litestream holds the tables that the pinned Litestream makes in a database it copies, by
// their exact text. Each may be there or not.
var litestream = map[string]string{
	"table _litestream_seq":  "CREATE TABLE _litestream_seq (id INTEGER PRIMARY KEY, seq INTEGER)",
	"table _litestream_lock": "CREATE TABLE _litestream_lock (id INTEGER)",
}

// DB is an opened and checked PriFly database.
type DB struct{ db *sql.DB }

// Close closes the database.
func (d *DB) Close() error { return d.db.Close() }

// profile is what a database is opened with and checked against. Tests change one part at a time.
type profile struct {
	settings       string // set on every connection. None of them is stored in the file
	driver, sqlite string
	build          func() (*debug.BuildInfo, bool)
	lineage        []Migration
}

func approved() (profile, error) {
	l, err := Lineage()
	return profile{
		settings: fmt.Sprintf("_pragma=busy_timeout(%d)&_pragma=synchronous(FULL)&_pragma=foreign_keys(1)", busyTimeout.Milliseconds()),
		driver:   driverVersion, sqlite: sqliteVersion, build: debug.ReadBuildInfo, lineage: l,
	}, err
}

// Open opens the existing database at path. It refuses one whose journal mode or schema is not
// exactly the approved one, a connection whose settings do not read back as P4's, and a SQLite
// or driver other than the qualified one. It never creates, converts or upgrades a database.
//
// It does not check the migration ledger yet, so no product code may call it.
func Open(ctx context.Context, path string) (*DB, error) {
	p, err := approved()
	if err != nil {
		return nil, err
	}
	return p.open(ctx, path)
}

func (p profile) open(ctx context.Context, path string) (_ *DB, err error) {
	defer func() {
		if err != nil {
			err = fmt.Errorf("open database %q: %w", path, err)
		}
	}()
	if err := p.checkDriver(); err != nil {
		return nil, err
	}
	db, err := p.connect(path)
	if err != nil {
		return nil, err
	}
	if err := p.checkSchema(ctx, db); err != nil {
		db.Close()
		return nil, err
	}
	return &DB{db}, nil
}

// checkDriver reads the driver's version from the binary's build information.
func (p profile) checkDriver() error {
	info, ok := p.build()
	if !ok {
		return errors.New("this binary has no build information, so its SQLite driver is unknown")
	}
	for _, m := range info.Deps {
		if m.Path == driverModule {
			if m.Replace != nil || m.Version != p.driver {
				return fmt.Errorf("the SQLite driver is %s (replaced: %t), not %s", m.Version, m.Replace != nil, p.driver)
			}
			return nil
		}
	}
	return fmt.Errorf("this binary's build information does not name %s", driverModule)
}

// connect returns a pool whose every connection has the settings and has read them back. The
// file must exist: mode=rw never creates it. The journal mode is only ever read: asking for WAL
// would convert a file in another mode. The settings change only the connection, and come first so
// that reading the mode can already wait for a lock.
func (p profile) connect(path string) (*sql.DB, error) {
	if strings.ContainsRune(path, 0) {
		return nil, errors.New("the path holds a NUL byte, where SQLite would end it")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	name := "file:" + (&url.URL{Path: abs}).EscapedPath() + "?mode=rw&" + p.settings
	return sql.OpenDB(connector{name, [][2]string{
		{"SELECT sqlite_version()", p.sqlite}, {"PRAGMA journal_mode", "wal"}, {"PRAGMA synchronous", "2"},
		{"PRAGMA foreign_keys", "1"}, {"PRAGMA busy_timeout", fmt.Sprint(busyTimeout.Milliseconds())},
	}}), nil
}

type connector struct {
	name string
	want [][2]string // a query, and its one accepted answer
}

func (c connector) Driver() driver.Driver { return &sqlite.Driver{} }

func (c connector) Connect(ctx context.Context) (_ driver.Conn, err error) {
	conn, err := c.Driver().Open(c.name)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			conn.Close()
		}
	}()
	for _, w := range c.want {
		rows, err := conn.(driver.QueryerContext).QueryContext(ctx, w[0], nil)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", w[0], err)
		}
		got := make([]driver.Value, 1)
		err = rows.Next(got)
		rows.Close()
		if err != nil || fmt.Sprint(got[0]) != w[1] {
			return nil, fmt.Errorf("%s answers %v (%v), not %s", w[0], got[0], err, w[1])
		}
	}
	return conn, nil
}

// checkSchema refuses a database whose schema objects are not exactly those the lineage makes.
// Litestream's two tables are the only addition.
func (p profile) checkSchema(ctx context.Context, db *sql.DB) error {
	fresh, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		return err
	}
	defer fresh.Close()
	fresh.SetMaxOpenConns(1)
	if _, err := ApplyDisposable(ctx, fresh, p.lineage, "reference", time.Now); err != nil {
		return err
	}
	want, err := objects(ctx, fresh)
	if err != nil {
		return err
	}
	got, err := objects(ctx, db)
	if err != nil {
		return err
	}
	for name, text := range got {
		w, ok := want[name]
		if !ok {
			w, ok = litestream[name]
		}
		if !ok || w != text {
			return fmt.Errorf("its schema has %q, which is not an approved one", name)
		}
	}
	for name := range want {
		if _, ok := got[name]; !ok {
			return fmt.Errorf("its schema has no %q", name)
		}
	}
	return nil
}

// objects is every schema object's exact text, by type and name.
func objects(ctx context.Context, db *sql.DB) (map[string]string, error) {
	rows, err := db.QueryContext(ctx, "SELECT type || ' ' || name, coalesce(sql, 'made by SQLite for ' || tbl_name) FROM sqlite_schema")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var name, text string
		if err := rows.Scan(&name, &text); err != nil {
			return nil, err
		}
		if _, twice := out[name]; twice {
			return nil, fmt.Errorf("its schema has %q twice", name)
		}
		out[name] = text
	}
	return out, rows.Err()
}
