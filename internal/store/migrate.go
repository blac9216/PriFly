// Package store holds PriFly's canonical SQLite layout: the migration lineage under
// migrations/, the calls that create and open a database of exactly that layout, a migration
// applier for disposable and test databases, the schema fingerprint, and the one call that
// writes records, Write. SQLite's lock keeps each write whole even if a second PriFly process
// runs. Proving that there is only one writer after a restart is #462's, not this package's.
// docs/adr/0032-implement-migrations-without-a-library.md records the choices.
//
// Open and Create never upgrade a database: Upgrade does, as a step of its own. ApplyDisposable is
// for disposable and test databases only (ADR-0020 §7): it does not quiesce authoritative work, check
// ACTIVE, or take the pre-upgrade checkpoint, so it must never be pointed at a canonical Factory database.
package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"time"
)

// Baseline is the schema baseline/epoch this lineage starts from. No pre-v1 consolidation
// (ADR-0020 §8) has happened, so the lineage starts from an empty database.
const Baseline = "empty"

//go:embed migrations
var embedded embed.FS

// Migration is one file of the lineage. ID is the file name without ".sql"; its first 20
// digits are the UTC timestamp that orders the lineage. Checksum is the lowercase hex
// SHA-256 of SQL.
type Migration struct {
	ID       string
	Checksum string
	SQL      string
}

var migrationName = regexp.MustCompile(`^([0-9]{20})_[a-z0-9]+(-[a-z0-9]+)*\.sql$`)

// Lineage returns the embedded migration lineage in order.
func Lineage() ([]Migration, error) { return ReadLineage(embedded, "migrations") }

// ReadLineage reads every file in dir as a migration and returns them in timestamp order:
// fs.ReadDir returns names in order, and every name begins with its 20-digit timestamp.
// It refuses a file that is not a migration, a malformed name or timestamp, and two
// migrations with the same 20-digit timestamp (ADR-0020 §1).
func ReadLineage(fsys fs.FS, dir string) ([]Migration, error) {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, fmt.Errorf("read migrations: %w", err)
	}
	var out []Migration
	seen := map[string]string{}
	for _, e := range entries {
		name := e.Name()
		m := migrationName.FindStringSubmatch(name)
		if m == nil || !e.Type().IsRegular() {
			return nil, fmt.Errorf("migration %q: not a regular file named YYYYMMDDHHMMSSffffff_<kebab-slug>.sql", name)
		}
		stamp := m[1]
		if _, err := time.Parse("20060102150405", stamp[:14]); err != nil {
			return nil, fmt.Errorf("migration %q: %s is not a valid UTC timestamp", name, stamp[:14])
		}
		if prev, ok := seen[stamp]; ok {
			return nil, fmt.Errorf("migration %q: timestamp %s is already used by %q", name, stamp, prev)
		}
		seen[stamp] = name
		body, err := fs.ReadFile(fsys, path.Join(dir, name))
		if err != nil {
			return nil, fmt.Errorf("read migration %q: %w", name, err)
		}
		sum := sha256.Sum256(body)
		out = append(out, Migration{ID: name[:len(name)-len(".sql")], Checksum: hex.EncodeToString(sum[:]), SQL: string(body)})
	}
	if len(out) == 0 {
		return nil, errors.New("read migrations: the lineage is empty")
	}
	return out, nil
}

// ledgerRow is one row of the migration ledger (ADR-0020 §6).
type ledgerRow struct{ id, checksum, baseline string }

// ApplyDisposable brings a disposable or test database to the end of lineage and returns
// the IDs it applied. The database must be empty or carry a migration ledger that is an
// ordered prefix of lineage under Baseline (ADR-0020 §2): every recorded migration must be
// the lineage's migration at that position, with the same checksum. Otherwise it fails
// closed and applies nothing. Each pending migration and its ledger row commit in one
// transaction, after which no foreign key may be violated.
func ApplyDisposable(ctx context.Context, db *sql.DB, lineage []Migration, factoryVersion string, now func() time.Time) ([]string, error) {
	if factoryVersion == "" {
		return nil, errors.New("apply migrations: the Factory version is empty")
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "PRAGMA foreign_keys = ON"); err != nil {
		return nil, err
	}
	recorded, err := readLedger(ctx, conn)
	if err != nil {
		return nil, fmt.Errorf("apply migrations: %w", err)
	}
	if err := orderedPrefix(recorded, lineage); err != nil {
		return nil, fmt.Errorf("apply migrations: %w", err)
	}
	var applied []string
	for _, m := range lineage[len(recorded):] {
		if err := applyInOne(ctx, conn, []Migration{m}, factoryVersion, now, func() error { return nil }); err != nil {
			return applied, err
		}
		applied = append(applied, m.ID)
	}
	return applied, nil
}

// orderedPrefix reports whether the recorded migrations are the lineage's first ones, with
// the same checksums, under Baseline.
func orderedPrefix(recorded []ledgerRow, lineage []Migration) error {
	if len(recorded) > len(lineage) {
		return fmt.Errorf("the ledger records %d migrations but the lineage has %d", len(recorded), len(lineage))
	}
	for i, r := range recorded {
		want := lineage[i]
		switch {
		case r.baseline != Baseline:
			return fmt.Errorf("recorded migration %s is under baseline %q, not %q", r.id, r.baseline, Baseline)
		case r.id != want.ID:
			return fmt.Errorf("recorded migration %d is %s, but the lineage has %s there; the ledger is not an ordered prefix of the lineage", i+1, r.id, want.ID)
		case r.checksum != want.Checksum:
			return fmt.Errorf("recorded migration %s has checksum %s, but its contents now have %s", r.id, r.checksum, want.Checksum)
		}
	}
	return nil
}

// readLedger reads the migration ledger in ID order. A database without the ledger table
// must hold no schema objects at all.
func readLedger(ctx context.Context, conn *sql.Conn) ([]ledgerRow, error) {
	var ledger, objects int
	err := conn.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE type = 'table' AND name = 'schema_migration'),
		count(*) FROM sqlite_schema WHERE name NOT GLOB 'sqlite_*'`).Scan(&ledger, &objects)
	if err != nil {
		return nil, err
	}
	if ledger == 0 {
		if objects != 0 {
			return nil, fmt.Errorf("the database has %d schema objects but no migration ledger", objects)
		}
		return nil, nil
	}
	rows, err := conn.QueryContext(ctx, "SELECT id, checksum, baseline FROM schema_migration ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ledgerRow
	for rows.Next() {
		var r ledgerRow
		if err := rows.Scan(&r.id, &r.checksum, &r.baseline); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// applyInOne applies ms, each with its ledger row, and then runs last, in one transaction. The context
// doesn't stop the COMMIT: SQLite may finish one that Go no longer waits for.
func applyInOne(ctx context.Context, conn *sql.Conn, ms []Migration, factoryVersion string, now func() time.Time, last func() error) (err error) {
	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_, _ = conn.ExecContext(context.Background(), "ROLLBACK")
		}
	}()
	for _, m := range ms {
		if err := applyOne(ctx, conn, m, factoryVersion, now().UTC()); err != nil {
			return fmt.Errorf("apply migration %s: %w", m.ID, err)
		}
	}
	if err := last(); err != nil {
		return err
	}
	_, err = conn.ExecContext(context.WithoutCancel(ctx), "COMMIT")
	return err
}

func applyOne(ctx context.Context, conn *sql.Conn, m Migration, factoryVersion string, at time.Time) error {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	savepoint := "migration_" + hex.EncodeToString(nonce[:])
	if _, err := conn.ExecContext(ctx, "SAVEPOINT "+savepoint); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, m.SQL); err != nil {
		return err
	}
	// A COMMIT, END or ROLLBACK in the migration's text ends the transaction and takes the
	// savepoint with it, even if the text then opens another transaction, and the text
	// cannot name the savepoint to release or roll back to it. So the RELEASE fails exactly
	// when the text ended this transaction: after a ROLLBACK its earlier statements are
	// undone; after a COMMIT or END they stay committed with no ledger row.
	if _, err := conn.ExecContext(ctx, "RELEASE "+savepoint); err != nil {
		return fmt.Errorf("the migration ends the applier's transaction, so its ledger row cannot commit with it: %w", err)
	}
	if _, err := conn.ExecContext(ctx, "INSERT INTO schema_migration (id, checksum, applied_at, factory_version, baseline) VALUES (?, ?, ?, ?, ?)",
		m.ID, m.Checksum, at.Format(time.RFC3339Nano), factoryVersion, Baseline); err != nil {
		return fmt.Errorf("record the migration: %w", err)
	}
	var violations int
	if err := conn.QueryRowContext(ctx, "SELECT count(*) FROM pragma_foreign_key_check").Scan(&violations); err != nil {
		return err
	}
	if violations != 0 {
		return fmt.Errorf("%d foreign key violations", violations)
	}
	return nil
}

// Fingerprint is the lowercase hex SHA-256 of the database's schema: every schema object
// SQLite does not name for itself, as its type, name, table and exact CREATE text, ordered
// by type and name, each field prefixed by a NULL flag and its length. Two databases have the same fingerprint
// exactly when they hold the same objects created by the same text.
func Fingerprint(ctx context.Context, db *sql.DB) (string, error) {
	rows, err := db.QueryContext(ctx, `SELECT type, name, tbl_name, sql FROM sqlite_schema
		WHERE name NOT GLOB 'sqlite_*' ORDER BY type, name`)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	h := sha256.New()
	for rows.Next() {
		var f [4]sql.NullString
		if err := rows.Scan(&f[0], &f[1], &f[2], &f[3]); err != nil {
			return "", err
		}
		for _, s := range f {
			var n [9]byte
			if s.Valid {
				n[0] = 1
			}
			binary.BigEndian.PutUint64(n[1:], uint64(len(s.String)))
			h.Write(n[:])
			h.Write([]byte(s.String))
		}
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
