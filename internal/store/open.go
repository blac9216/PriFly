package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"

	"modernc.org/sqlite"
)

// busyTimeout is how long a connection waits for another's lock: P4's bounded wait, at the value
// that the storage qualification measured.
const busyTimeout = 10 * time.Second

var factoryID = regexp.MustCompile(`^fac_[0-9a-f]{32}$`)

// The qualified tuple (P4): the driver's module version, and the SQLite it carries.
const (
	driverModule  = "modernc.org/sqlite"
	driverVersion = "v1.64.0"
	sqliteVersion = "3.54.1"
)

// ErrVersion says that the database may be sound, and that this program is not the one for it: it knows other migrations, or it
// was built with another SQLite. The right program or an upgrade helps, and nothing has to be restored.
var ErrVersion = errors.New("this program and the database are of different versions")

// litestream holds the tables that the pinned Litestream makes in a database it copies, by
// their exact text. Each may be there or not.
var litestream = map[string]string{
	"table _litestream_seq":  "CREATE TABLE _litestream_seq (id INTEGER PRIMARY KEY, seq INTEGER)",
	"table _litestream_lock": "CREATE TABLE _litestream_lock (id INTEGER)",
}

// DB is an opened and checked PriFly database. It gives out neither of its connections, so
// only this package can write. The reading one is no exception: SQLite lets a connection opened
// read-only attach the same file again and write to it.
type DB struct {
	write   *sql.DB // one connection, so one write at a time
	read    *sql.DB // opened read-only
	schemas *Schemas
	factory string

	// Tests stop a write at a named point, or make its commit fail.
	at     func(point string)
	commit func(context.Context, *sql.Conn) error
}

// Factory returns the ID of the one Factory that the database belongs to.
func (d *DB) Factory() string { return d.factory }

// Close closes the database.
func (d *DB) Close() error { return errors.Join(d.read.Close(), d.write.Close()) }

// profile is what a database is opened with and checked against. Tests change one part at a time.
type profile struct {
	settings       string // set on every connection. None of them is stored in the file
	driver, sqlite string
	build          func() (*debug.BuildInfo, bool)
	lineage        []Migration
	identity       func() // called before the identity is written
}

func approved() (profile, error) {
	l, err := Lineage()
	return profile{
		settings: fmt.Sprintf("_pragma=busy_timeout(%d)&_pragma=synchronous(FULL)&_pragma=foreign_keys(1)", busyTimeout.Milliseconds()),
		driver:   driverVersion, sqlite: sqliteVersion, build: debug.ReadBuildInfo, lineage: l, identity: func() {},
	}, err
}

// Open opens the existing database at path. It refuses one whose journal mode, schema or
// migrations are not exactly the approved ones, a connection whose settings do not read back as
// P4's, and a SQLite or driver other than the qualified one. It never creates, converts or
// upgrades a database.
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
		return nil, fmt.Errorf("%w: %w", ErrVersion, err)
	}
	schemas, err := RecordSchemas()
	if err != nil {
		return nil, err
	}
	d := &DB{schemas: schemas, at: func(string) {}, commit: commitNow}
	if d.write, err = p.connect(path, "rw", "wal"); err != nil {
		return nil, err
	}
	d.write.SetMaxOpenConns(1)
	if d.read, err = p.connect(path, "ro", "wal"); err != nil {
		return nil, err
	}
	if err := p.checkContents(ctx, d.write, &d.factory); err != nil {
		d.Close()
		return nil, err
	}
	return d, nil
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
// file must exist: neither mode, rw or ro, creates it. The journal mode is only ever read: asking
// for WAL would convert a file in another mode. The settings change only the connection, and come
// first so that reading the mode can already wait for a lock.
func (p profile) connect(path, mode, journal string) (*sql.DB, error) {
	abs, err := absolute(path)
	if err != nil {
		return nil, err
	}
	name := "file:" + (&url.URL{Path: abs}).EscapedPath() + "?mode=" + mode + "&" + p.settings
	return sql.OpenDB(connector{name, [][3]string{
		{askVersion, p.sqlite}, {"PRAGMA journal_mode", journal, cutShort},
		{"PRAGMA synchronous", "2"}, {"PRAGMA foreign_keys", "1"},
		{"PRAGMA busy_timeout", fmt.Sprint(busyTimeout.Milliseconds())},
	}}), nil
}

func absolute(path string) (string, error) {
	if strings.ContainsRune(path, 0) {
		return "", errors.New("the path holds a NUL byte, where SQLite would end it")
	}
	return filepath.Abs(path)
}

const askVersion = "SELECT sqlite_version()"

// cutShort is added to the refusals that a killed creation's file gets.
const cutShort = ": if its creation was cut short, remove it"

type connector struct {
	name string
	want [][3]string // a query, its one accepted answer, and what another may mean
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
			err = fmt.Errorf("%s answers %v (%v), not %s%s", w[0], got[0], err, w[1], w[2])
			if w[0] == askVersion {
				err = fmt.Errorf("%w: %w", ErrVersion, err)
			}
			return nil, err
		}
	}
	return conn, nil
}

// checkContents refuses a database whose migrations or schema objects are not exactly those
// of the lineage, or that names no Factory. Litestream's two tables are the only addition. It
// sets factory to the Factory's ID.
func (p profile) checkContents(ctx context.Context, db *sql.DB, factory *string) error {
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	recorded, err := readLedger(ctx, conn)
	if err != nil {
		return err
	}
	if err := orderedPrefix(recorded, p.lineage); err != nil {
		return fmt.Errorf("%w: %w", ErrVersion, err)
	}
	if len(recorded) == 0 {
		return errors.New("it holds no layout" + cutShort)
	}
	if n := len(recorded); n < len(p.lineage) {
		return fmt.Errorf("%w: migration %s is pending, and opening never upgrades", ErrVersion, p.lineage[n].ID)
	}
	want, err := layoutOf(ctx, p.lineage)
	if err != nil {
		return err
	}
	got, err := objects(ctx, conn)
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
	err = conn.QueryRowContext(ctx, "SELECT id FROM factory_identity").Scan(factory)
	if errors.Is(err, sql.ErrNoRows) {
		return errors.New("it names no Factory")
	}
	return err
}

// layout is the last lineage that a database was checked against, and its objects. Every publication opens a copy, and
// applying the whole lineage again takes most of that.
var layout struct {
	sync.Mutex
	lineage []Migration
	objects map[string]string // never changed
}

// layoutOf is what a fresh database has after the whole lineage. A failure is not kept.
func layoutOf(ctx context.Context, lineage []Migration) (map[string]string, error) {
	layout.Lock()
	defer layout.Unlock()
	if layout.objects != nil && slices.Equal(layout.lineage, lineage) {
		return layout.objects, nil
	}
	fresh, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		return nil, err
	}
	defer fresh.Close()
	fresh.SetMaxOpenConns(1)
	if _, err := ApplyDisposable(ctx, fresh, lineage, "reference", time.Now); err != nil {
		return nil, err
	}
	out, err := objects(ctx, fresh)
	if err == nil {
		layout.lineage, layout.objects = slices.Clone(lineage), out
	}
	return out, err
}

// objects is every schema object's exact text, by type and name.
func objects(ctx context.Context, db interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}) (map[string]string, error) {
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

// Create makes a new database at path for the Factory whose ID is factory, with the whole
// lineage and that ID written in one transaction. The ID is the bootstrap manifest's: storing
// it gives nobody the authority to create a Factory.
//
// It refuses a path where the database or a journal of one already exists. If it fails, it
// removes what it made. If it is killed, it may leave a file. Create always refuses that one,
// Open refuses it unless it is complete, and the operator removes it.
func Create(ctx context.Context, path, factory, factoryVersion string, now func() time.Time) error {
	p, err := approved()
	if err != nil {
		return err
	}
	return p.create(ctx, path, factory, factoryVersion, now)
}

func (p profile) create(ctx context.Context, path, factory, factoryVersion string, now func() time.Time) (err error) {
	defer func() {
		if err != nil {
			err = fmt.Errorf("create database %q: %w", path, err)
		}
	}()
	if !factoryID.MatchString(factory) {
		return fmt.Errorf("%q is not a Factory ID", factory)
	}
	if err := p.checkDriver(); err != nil {
		return err
	}
	file, err := absolute(path)
	if err != nil {
		return err
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(file + suffix); !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%s%s is in the way: %w", file, suffix, errors.Join(fs.ErrExist, err))
		}
	}
	f, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("%w%s", err, cutShort)
	} else if err != nil {
		return err
	}
	f.Close()
	defer func() {
		if err != nil {
			for _, suffix := range []string{"-wal", "-shm", "-journal", ""} {
				if e := os.Remove(file + suffix); e != nil && !errors.Is(e, fs.ErrNotExist) {
					err = errors.Join(err, e)
				}
			}
		}
	}()
	db, err := p.connect(file, "rw", "delete")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	var mode string
	if err := conn.QueryRowContext(ctx, "PRAGMA journal_mode = WAL").Scan(&mode); err != nil || mode != "wal" {
		return fmt.Errorf("the journal mode is %q (%v), not wal", mode, err)
	}
	return applyInOne(ctx, conn, p.lineage, factoryVersion, now, func() error {
		p.identity()
		_, err := conn.ExecContext(ctx, "INSERT INTO factory_identity (singleton, id) VALUES (1, ?)", factory)
		return err
	})
}
