package main

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/superfly/ltx"
)

// image is the verifier image (ADR-0033, "Incremental remote verification"): a database file that only verify
// writes. at is the replica position (TXID) it holds and sha256 its digest there, as last recorded. Its input is
// what the store returns, and never the writer's database, WAL or local replica files.
type image struct {
	path   string
	at     uint64
	sha256 string
}

// verify advances the image to position to and checks it there: results are the content digests of the command
// results at runner sequences first, first+1 and so on, and the last of them must be the image's last sequence.
// In order: the image must match its recorded digest; every new level-0 file is read from the store by its exact
// name; every one of them is decoded whole; and only then is any page written. On success at and sha256 are the
// new position's. On any error the image is removed, and seeding another is the caller's.
func (im *image) verify(o objects, st *runState, to uint64, first int64, results []string) (err error) {
	defer func() {
		if err != nil {
			err = errors.Join(fmt.Errorf("verifier image discarded: %w", err), os.Remove(im.path))
			*im = image{path: im.path}
		}
	}()
	if got, err := fileSHA256(im.path); err != nil || got != im.sha256 {
		return fmt.Errorf("the image's SHA-256 is %q, not the recorded %q (%v)", got, im.sha256, err)
	}
	if to <= im.at {
		return fmt.Errorf("position %016x is not after the image's %016x", to, im.at)
	}
	if err := im.apply(o, to); err != nil {
		return err
	}
	if err := checkImage(im.path, st.Lineage, first, results); err != nil {
		return err
	}
	im.at = to
	im.sha256, err = fileSHA256(im.path)
	return err
}

func fileSHA256(path string) (string, error) {
	b, err := os.ReadFile(path)
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:]), err
}

// errWholeDatabase refuses a file, after the lineage's first, that holds every page of the database (ADR-0033;
// persistence-and-durability.md, "Incremental remote verification"). Litestream writes one from the local database
// when it can't prove continuity, so it may carry local damage that every other check here agrees with. Only a
// comparison of rows with the previous image could accept it, and the probe has none.
var errWholeDatabase = errors.New("a later file holds every page of the database")

func level0Key(txid uint64) string { return fmt.Sprintf("0000/%016x-%016x.ltx", txid, txid) }

// apply reads the level-0 files of the positions after the image's, up to to, and writes their pages. Every file is
// read and decoded whole before the first page is written, so one that fails any check leaves the image as it was.
func (im *image) apply(o objects, to uint64) error {
	var files []*ltxFile
	for txid := im.at + 1; txid <= to; txid++ {
		b, _, err := o.get(level0Key(txid))
		if err != nil {
			return err
		}
		d, err := decode(b)
		if err != nil {
			return fmt.Errorf("%s: %w", level0Key(txid), err)
		}
		if uint64(d.MinTXID) != txid || uint64(d.MaxTXID) != txid {
			return fmt.Errorf("%s holds positions %s to %s", level0Key(txid), d.MinTXID, d.MaxTXID)
		}
		if txid > 1 && len(d.pages) >= int(d.Commit) { // the lineage's first file always does
			return fmt.Errorf("%s: %w (%d)", level0Key(txid), errWholeDatabase, d.Commit)
		}
		files = append(files, d)
	}
	f, err := os.OpenFile(im.path, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	for _, d := range files {
		for pgno, page := range d.pages {
			if _, err := f.WriteAt(page, int64(pgno-1)*int64(d.PageSize)); err != nil {
				return err
			}
		}
		if err := f.Truncate(int64(d.Commit) * int64(d.PageSize)); err != nil {
			return err
		}
	}
	return nil
}

type ltxFile struct {
	ltx.Header
	pages map[uint32][]byte
}

// decode reads one LTX file to its end, where Close checks its page index and its checksum.
func decode(b []byte) (*ltxFile, error) {
	d := ltx.NewDecoder(bytes.NewReader(b))
	if err := d.DecodeHeader(); err != nil {
		return nil, fmt.Errorf("header: %w", err)
	}
	f := &ltxFile{d.Header(), map[uint32][]byte{}}
	for {
		var p ltx.PageHeader
		page := make([]byte, f.PageSize)
		if err := d.DecodePage(&p, page); err == io.EOF {
			return f, d.Close()
		} else if err != nil {
			return nil, fmt.Errorf("page: %w", err)
		}
		f.pages[p.Pgno] = page
	}
}

// openImage opens the image so that nothing is written in it. It isn't opened read-only, because SQLite's integrity check
// then leaves out the CHECK rules.
func openImage(path string) (*sql.DB, error) {
	return sql.Open("sqlite", "file:"+path+"?mode=rw&_pragma=query_only(1)")
}

// checkImage reads the image: SQLite integrity, foreign keys, the migration lineage, the replica lineage, its last
// sequence exactly, and each member's result.
func checkImage(path, lineage string, first int64, results []string) error {
	db, err := openImage(path)
	if err != nil {
		return err
	}
	defer db.Close()
	var integrity, ledger, want string
	var violations int
	if err := db.QueryRow("PRAGMA integrity_check").Scan(&integrity); err != nil || integrity != "ok" {
		return fmt.Errorf("integrity check: %q %v", integrity, err)
	}
	migrations, err := measuredLineage()
	if err != nil {
		return err
	}
	for _, m := range migrations {
		want += m.ID + " " + m.Checksum + "\n"
	}
	err = db.QueryRow(`SELECT (SELECT count(*) FROM pragma_foreign_key_check),
		(SELECT group_concat(id || ' ' || checksum || char(10), '' ORDER BY id) FROM schema_migration)`).Scan(&violations, &ledger)
	if err != nil || violations != 0 || ledger != want {
		return fmt.Errorf("%d foreign-key violations, migration lineage %q %v, want none and %q", violations, ledger, err, want)
	}
	seq, fixtureSeq, got, err := readState(db)
	if err != nil || got != lineage {
		return fmt.Errorf("replica lineage %q %v, want %q", got, err, lineage)
	}
	if last := first + int64(len(results)) - 1; seq != last {
		return fmt.Errorf("the image ends at sequence %d, not %d", seq, last)
	}
	for i, want := range results {
		if got, err := resultAt(db, fixtureSeq+first+int64(i)); err != nil || got != want {
			return fmt.Errorf("sequence %d has result %q %v, want %q", first+int64(i), got, err, want)
		}
	}
	return nil
}

// resultAt is the content digest of the command result at an application sequence.
func resultAt(db interface{ QueryRow(string, ...any) *sql.Row }, seq int64) (digest string, err error) {
	err = db.QueryRow(`SELECT r.content FROM application_transaction t JOIN command_result c ON c.id = t.command_id
		JOIN record_revision r ON r.record_id = c.id AND r.revision = c.revision WHERE t.sequence = ?`, seq).Scan(&digest)
	return digest, err
}
