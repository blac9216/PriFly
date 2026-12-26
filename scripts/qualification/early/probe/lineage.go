package main

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
)

// The start of a lineage (ADR-0033; persistence-and-durability.md, "Incremental remote verification"). No digest
// vouches for the first position yet, so the FULL receipt rests on this check.

// source is a source copy: a database that the writer never opened, its recorded digest and its lineage. For a first
// lineage it is a second build from the same seed; for a successor, a restored copy of the predecessor.
type source struct{ path, sha256, lineage string }

func (st *runState) sourcePath() string { return filepath.Join(st.Dir, "source.db") }

// openLineage makes the verifier image a stock restore of the lineage's first published position. A rebuild from an
// empty file and the level-0 files must be byte-equal to it. Both share those files, so they agree on a record that was
// already damaged in the writer's file; only the comparison with the source copy shows that.
func openLineage(o objects, st *runState, txid uint64, src source) error {
	want := fmt.Sprintf("%016x", txid)
	if got, err := stockRestore(st, want, st.imagePath()); err != nil || got != want {
		return fmt.Errorf("litestream restored TXID %q, want %s (%v)", got, want, err)
	}
	rebuild := &image{path: filepath.Join(st.Dir, "rebuild.db")}
	defer os.Remove(rebuild.path)
	if err := errors.Join(os.WriteFile(rebuild.path, nil, 0o600), rebuild.apply(o, txid)); err != nil {
		return fmt.Errorf("rebuild from level-0 files: %w", err)
	}
	sum, err := fileSHA256(st.imagePath())
	if got, rerr := fileSHA256(rebuild.path); err != nil || rerr != nil || got != sum {
		return fmt.Errorf("the rebuild from level-0 files is %s, not the stock restore's %s (%v)", got, sum, errors.Join(err, rerr))
	}
	if err := checkImage(st.imagePath(), st.Lineage, 1, nil); err != nil {
		return err
	}
	if got, err := fileSHA256(src.path); err != nil || got != src.sha256 {
		return fmt.Errorf("the source copy's SHA-256 is %q, not the recorded %q (%v)", got, src.sha256, err)
	}
	if err := sameContent(st.imagePath(), st.Lineage, src); err != nil {
		return err
	}
	st.Published = &position{0, txid, sum}
	return st.save()
}

// sameContent requires the image to hold the source copy's objects and rows and nothing else. The two tables that
// Litestream makes don't count, in the image or in a restored copy. Each file must hold its own lineage in its
// provenance row, the one value that may differ.
func sameContent(path, lineage string, src source) error {
	var held [2]map[string]string
	for i, f := range []source{{path: path, lineage: lineage}, src} {
		db, err := openImage(f.path)
		if err != nil {
			return err
		}
		defer db.Close()
		if held[i], err = content(db, f.lineage); err != nil {
			return err
		}
	}
	got, want := held[0], held[1]
	for _, own := range []string{"table _litestream_seq", "table _litestream_lock"} {
		delete(got, own)
		delete(want, own)
	}
	var differ []string
	for object, digest := range want {
		if got[object] != digest {
			differ = append(differ, object)
		}
		delete(got, object)
	}
	for object := range got {
		differ = append(differ, object)
	}
	if slices.Sort(differ); len(differ) > 0 {
		return fmt.Errorf("the image differs from the source copy in %q", differ)
	}
	return nil
}

// content digests each object of a database by its type and name: its definition and, for a table, every row's values
// and their types, in the table's order. The provenance row's lineage is left out if it is the one given.
func content(db *sql.DB, lineage string) (map[string]string, error) {
	digests, tables := map[string]string{}, []string{}
	err := each(db, "SELECT type, name, tbl_name, sql FROM sqlite_schema", func(_ []string, v []any) {
		object := fmt.Sprintf("%s %s", v[0], v[1])
		if digests[object] = fmt.Sprintf("%q", v); v[0] == "table" {
			tables = append(tables, v[1].(string))
		}
	})
	for _, table := range tables {
		h, n := sha256.New(), 0
		err = errors.Join(err, each(db, `SELECT * FROM "`+table+`"`, func(cols []string, v []any) {
			for i := range v {
				if table == "q13_fixture_provenance" && cols[i] == "lineage" && v[i] == lineage {
					v[i] = nil
				}
				fmt.Fprintf(h, "%T %x|", v[i], v[i])
			}
			n++
		}))
		digests["table "+table] += fmt.Sprintf(" %d rows %x", n, h.Sum(nil))
	}
	return digests, err
}

func each(db *sql.DB, query string, row func(cols []string, v []any)) error {
	rs, err := db.Query(query)
	if err != nil {
		return err
	}
	defer rs.Close()
	cols, err := rs.Columns()
	v, to := make([]any, len(cols)), make([]any, len(cols))
	for i := range v {
		to[i] = &v[i]
	}
	for err == nil && rs.Next() {
		if err = rs.Scan(to...); err == nil {
			row(cols, v)
		}
	}
	return errors.Join(err, rs.Err())
}
