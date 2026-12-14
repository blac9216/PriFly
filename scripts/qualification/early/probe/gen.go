package main

import (
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"hash"
	"strings"

	_ "modernc.org/sqlite" // pure-Go SQLite driver, registered as "sqlite"
)

// The P13 fixed fixture (deployment-parameters.md "P13 fixed fixture and measurement method"), on a
// probe-local schema: the canonical database schema is not designed yet, so these tables stand in for it.
const (
	generatorVersion = "prifly-q13-p13/v1"
	dbMinBytes       = 48 << 20
	dbMaxInitial     = 52 << 20
	dbMaxBytes       = 64 << 20
	paddingBytes     = 64 << 10
)

// dbFillBytes is where padding stops: at the first page count at or past it, inside 48–52 MiB.
// dbCeilingBytes is the most a command may grow the database to during a run.
var dbFillBytes, dbCeilingBytes int64 = 50 << 20, dbMaxBytes

const schema = `
CREATE TABLE meta(key TEXT PRIMARY KEY, value TEXT NOT NULL) STRICT;
CREATE TABLE application_sequence(id INTEGER PRIMARY KEY CHECK (id = 1), seq INTEGER NOT NULL, state TEXT NOT NULL) STRICT;
CREATE TABLE work_items(id INTEGER PRIMARY KEY, status TEXT NOT NULL CHECK (status IN ('integrated', 'blocked', 'awaiting-release', 'eligible')),
  title TEXT NOT NULL, revision INTEGER NOT NULL) STRICT;
CREATE TABLE prerequisites(item INTEGER NOT NULL REFERENCES work_items(id), prerequisite INTEGER NOT NULL REFERENCES work_items(id),
  PRIMARY KEY (item, prerequisite)) STRICT;
CREATE TABLE findings(id INTEGER PRIMARY KEY, item INTEGER NOT NULL REFERENCES work_items(id), resolved INTEGER NOT NULL CHECK (resolved IN (0, 1)),
  body TEXT NOT NULL) STRICT;
CREATE INDEX findings_open ON findings(resolved, item);
CREATE TABLE targets(id INTEGER PRIMARY KEY, revision TEXT NOT NULL UNIQUE) STRICT;
CREATE TABLE ledger(id INTEGER PRIMARY KEY, item INTEGER NOT NULL REFERENCES work_items(id), kind TEXT NOT NULL, body TEXT NOT NULL) STRICT;
CREATE INDEX ledger_item ON ledger(item, id);
CREATE TABLE padding(sha256 TEXT PRIMARY KEY, body BLOB NOT NULL) STRICT;
CREATE TABLE commands(seq INTEGER PRIMARY KEY, n INTEGER NOT NULL, kind TEXT NOT NULL, payload_sha256 TEXT NOT NULL,
  payload_bytes INTEGER NOT NULL, before TEXT NOT NULL, after TEXT NOT NULL) STRICT;
`

// stream is a deterministic byte stream: SHA-256 of label and a block counter.
func stream(label string, n int) []byte {
	out := make([]byte, 0, n+sha256.Size)
	var ctr [8]byte
	for i := uint64(0); len(out) < n; i++ {
		binary.BigEndian.PutUint64(ctr[:], i)
		s := sha256.Sum256(append([]byte(label+"\x00"), ctr[:]...))
		out = append(out, s[:]...)
	}
	return out[:n]
}

// payload is command n's content-addressed artifact: distinct for every (seed, n, kind) and size.
func payload(seed int64, n int, kind string, size int) []byte {
	return stream(fmt.Sprintf("payload|%d|%d|%s", seed, n, kind), size)
}

// openDB opens path with the P4 settings: WAL, synchronous FULL, foreign keys on. Every transaction begins
// IMMEDIATE, taking the write lock first: Litestream writes to the database too (_litestream_seq), and a
// transaction that read first and then needed the write lock while Litestream held it would fail at once with
// SQLITE_BUSY, because SQLite does not wait on the busy timeout for a reader's upgrade.
func openDB(path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)&_pragma=foreign_keys(1)&_pragma=busy_timeout(10000)&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, db.Ping()
}

func dbSize(q interface {
	QueryRow(string, ...any) *sql.Row
}) (int64, error) {
	var pages, size int64
	if err := q.QueryRow("PRAGMA page_count").Scan(&pages); err != nil {
		return 0, err
	}
	err := q.QueryRow("PRAGMA page_size").Scan(&size)
	return pages * size, err
}

// generate writes the P13 fixture into a new database at path and returns its generator identity
// (version and the SHA-256 of the schema and every generated row, in insertion order) and its size in bytes. It refuses,
// rather than shrinking the workload, when the result falls outside 48–52 MiB.
func generate(path string, seed int64, lineage string) (generator string, size int64, err error) {
	db, err := openDB(path)
	if err != nil {
		return "", 0, err
	}
	defer db.Close()
	if _, err := db.Exec(schema); err != nil {
		return "", 0, err
	}
	tx, err := db.Begin()
	if err != nil {
		return "", 0, err
	}
	defer tx.Rollback()
	h := sha256.New()
	fmt.Fprintf(h, "%s\n", schema) // the identity binds the tables, indexes and constraints as well as the rows
	ins := func(q string, args ...any) error {
		fmt.Fprintf(h, "%s", q)
		for _, a := range args {
			if b, blob := a.([]byte); blob {
				s := sha256.Sum256(b)
				a = "blob:" + hex.EncodeToString(s[:])
			}
			fmt.Fprintf(h, "|%v", a)
		}
		h.Write([]byte("\n"))
		_, err := tx.Exec(q, args...)
		return err
	}
	rng := stream(fmt.Sprintf("fixture|%s|%d", generatorVersion, seed), 4*(1+500+1000+10000))
	pick := func(i, n int) int { return int(binary.BigEndian.Uint32(rng[4*i:])%uint32(n)) + 1 }
	steps := []func() error{
		func() error {
			return ins("INSERT INTO application_sequence VALUES (1, 0, ?)", hex.EncodeToString(stream("state0", 32)))
		},
		func() error {
			// 300 integrated/validated, 100 blocked on a declared prerequisite, 50 awaiting release, 50 eligible.
			for i := 1; i <= 500; i++ {
				status := map[bool]string{true: "integrated"}[i <= 300]
				switch {
				case i > 450:
					status = "eligible"
				case i > 400:
					status = "awaiting-release"
				case i > 300:
					status = "blocked"
				}
				if err := ins("INSERT INTO work_items VALUES (?, ?, ?, 0)", i, status, fmt.Sprintf("work item %d", i)); err != nil {
					return err
				}
			}
			return nil
		},
		func() error { // each blocked item declares one eligible item as its prerequisite
			for i := 301; i <= 400; i++ {
				if err := ins("INSERT INTO prerequisites VALUES (?, ?)", i, 450+pick(i, 50)); err != nil {
					return err
				}
			}
			return nil
		},
		func() error { // 1,000 Findings, the first 200 unresolved
			for i := 1; i <= 1000; i++ {
				if err := ins("INSERT INTO findings VALUES (?, ?, ?, ?)", i, pick(500+i, 500), map[bool]int{true: 0, false: 1}[i <= 200], fmt.Sprintf("finding %d", i)); err != nil {
					return err
				}
			}
			return nil
		},
		func() error { // 100 exact target revisions
			for i := 1; i <= 100; i++ {
				if err := ins("INSERT INTO targets VALUES (?, ?)", i, hex.EncodeToString(stream(fmt.Sprintf("target|%d|%d", seed, i), 20))); err != nil {
					return err
				}
			}
			return nil
		},
		func() error { // 10,000 Ledger events, each naming an existing Work Item
			kinds := []string{"created", "planned", "attempt-started", "attempt-result", "finding-opened", "finding-resolved", "validated", "integrated"}
			for i := 1; i <= 10000; i++ {
				if err := ins("INSERT INTO ledger VALUES (?, ?, ?, ?)", i, pick(1500+i, 500), kinds[i%len(kinds)], fmt.Sprintf("event %d", i)); err != nil {
					return err
				}
			}
			return nil
		},
	}
	for _, s := range steps {
		if err := s(); err != nil {
			return "", 0, err
		}
	}
	for i := 0; ; i++ { // content-addressed historical padding up to the fill size
		if size, err = dbSize(tx); err != nil {
			return "", 0, err
		}
		if size >= dbFillBytes {
			break
		}
		b := stream(fmt.Sprintf("padding|%d|%d", seed, i), paddingBytes)
		s := sha256.Sum256(b)
		if err := ins("INSERT INTO padding VALUES (?, ?)", hex.EncodeToString(s[:]), b); err != nil {
			return "", 0, err
		}
	}
	generator = generatorVersion + ":sha256:" + sumHex(h)
	if _, err := tx.Exec("INSERT INTO meta VALUES ('generator', ?), ('seed', ?), ('lineage', ?)", generator, fmt.Sprint(seed), lineage); err != nil {
		return "", 0, err
	}
	if err := tx.Commit(); err != nil {
		return "", 0, err
	}
	if _, err := db.Exec("PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		return "", 0, err
	}
	var ok string
	if err := db.QueryRow("PRAGMA integrity_check").Scan(&ok); err != nil || ok != "ok" {
		return "", 0, fmt.Errorf("generated database fails integrity_check: %q %v", ok, err)
	}
	if size, err = dbSize(db); err != nil {
		return "", 0, err
	}
	if size < dbMinBytes || size > dbMaxInitial {
		return "", 0, fmt.Errorf("generated database is %d bytes, outside %d..%d", size, dbMinBytes, dbMaxInitial)
	}
	return generator, size, nil
}

func sumHex(h hash.Hash) string { return hex.EncodeToString(h.Sum(nil)) }

// kindChange is the domain change a command of kind applies, so no command is a no-op.
func kindChange(kind string, n int) (string, []any) {
	switch kind {
	case "package-revision":
		return "UPDATE work_items SET revision = revision + 1 WHERE id = ?", []any{(n-1)%500 + 1}
	case "attempt-result":
		return "INSERT INTO ledger(item, kind, body) VALUES (?, 'attempt-result', ?)", []any{(n-1)%500 + 1, fmt.Sprintf("command %d", n)}
	case "finding-review":
		return "UPDATE findings SET resolved = 1 - resolved WHERE id = ?", []any{(n-1)%1000 + 1}
	case "target-reconciliation":
		return "INSERT INTO targets(revision) VALUES (?)", []any{fmt.Sprintf("reconciled-%d", n)}
	case "renewal":
		return "INSERT INTO meta VALUES ('renewal', '1') ON CONFLICT(key) DO UPDATE SET value = value + 1", nil
	}
	return "", nil
}

var validKinds = strings.Fields("package-revision attempt-result finding-review target-reconciliation")
