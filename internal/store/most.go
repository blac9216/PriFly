package store

import (
	"context"
	"errors"
)

// Size is the most that a commit changes in the database file, in bytes.
type Size struct {
	New int64 // in pages that it adds
	Old int64 // in pages that are there already, if the file has so many
}

// A record has a row in at most 11 B-trees, and a new revision moves some of its entries. A needed artifact and
// a body have a row in at most 4. Beside a leaf in each, a commit changes pages that split, and their parents. The
// members of a list are side by side, and have at most one index. Those that a new revision drops are not counted: what
// each commit changes has room for 3,000 of them.
const recordPages, partPages, memberPages = 16 * 4096, 6 * 4096, 4096

// copies is so many more copies of a text, in rows and in indexes. A long key leaves an index's page for pages of its own,
// of which the last is hardly used. The caller doubles the number.
func copies(text string, n int64) int64 {
	size := int64(len(text))
	if size > 900 {
		size += 2048
	}
	return n * size
}

func (s *Size) add(t Size) { s.New, s.Old = s.New+t.New, s.Old+t.Old }

// sized is what one record takes, with the body that it names, as its bytes say it. extra is for bytes that are not in b.
func sized(b []byte, extra int64) (Size, error) {
	v, err := decodeRecord(b)
	if err != nil {
		return Size{}, err
	}
	r := row{value: v}
	r.Kind, _ = at(v, "kind").(string)
	external, _ := required(v)
	bytes, parts, members := int64(len(b))+extra, int64(len(external)), int64(0)
	for _, a := range external {
		bytes += copies(a.Location, 4) // in artifact and in artifact_pin, each with an index
	}
	for _, c := range recordKinds[r.Kind].columns {
		if text, _ := at(v, c.path).(string); len(text) > 100 { // the KiB below is enough for shorter ones
			bytes += copies(text, 2) // in its column, and in an index if it has one
		}
	}
	for _, l := range recordKinds[r.Kind].links {
		list, _ := at(v, l.list).([]any)
		members += int64(len(list))
	}
	if body, held := r.held(); held {
		bytes, parts = bytes+body.Size, parts+1
	}
	s := Size{2 * (bytes + 1024 + 256*(parts+members)), recordPages + parts*partPages + members*memberPages} // with 1 KiB, and 256 bytes, of keys
	if r.Kind == "command_result" {
		s.add(Size{1 << 18, 4 * recordPages}) // what each commit changes
	}
	return s, nil
}

// Most is the most that w changes, once its Command is set. Wrote never says more of the same write.
func (w Write) Most() (all Size, err error) {
	records := []map[string]any{w.result(nil)}
	for i, e := range w.Events {
		records = append(records, e.record(i))
	}
	changes := int64(len(w.Events) + len(w.Records))
	for i, r := range append(records, w.Records...) {
		b, err := Canonical(r)
		if err != nil {
			return Size{}, err
		}
		extra := int64(1024) // its provenance
		if i == 0 {
			extra += changes * 160 // what the result says of each
		}
		s, err := sized(b, extra)
		if err != nil {
			return Size{}, err
		}
		all.add(s)
	}
	for _, n := range w.Names {
		all.add(n.most())
	}
	if w.Receipt != nil {
		all.add(receipts(1, int64(len(w.Receipt.Body))))
	}
	if w.Audit != nil {
		all.add(receipts(1, 0))
	}
	return all, nil
}

func (n Name) most() Size {
	return Size{2 * (copies(n.Name+n.Digest+n.ID, 1) + 256), 4 * 4096} // each has its place anywhere in the table
}

func receipts(n, bytes int64) Size { return Size{2 * (bytes + n*1024), n * partPages} }

// Wrote is Most for everything that was committed after a sequence.
func (d *DB) Wrote(ctx context.Context, sequence int64) (all Size, err error) {
	rows, err := d.read.QueryContext(ctx, `SELECT c.bytes FROM record_revision r JOIN record_content c ON c.digest = r.content WHERE r.application_sequence > ?`, sequence)
	if err != nil {
		return Size{}, err
	}
	defer rows.Close()
	names, err := d.read.QueryContext(ctx, `SELECT name, digest, record_id FROM record_name WHERE application_sequence > ?`, sequence)
	if err != nil {
		return Size{}, err
	}
	defer names.Close()
	for names.Next() {
		var n Name
		if err := names.Scan(&n.Name, &n.Digest, &n.ID); err != nil {
			return Size{}, err
		}
		all.add(n.most())
	}
	for rows.Next() {
		var b []byte
		if err := rows.Scan(&b); err != nil {
			return Size{}, err
		}
		s, err := sized(b, 0)
		if err != nil {
			return Size{}, err
		}
		all.add(s)
	}
	var n, bytes int64
	err = d.read.QueryRowContext(ctx, `SELECT count(*), coalesce(sum(octet_length(body)), 0) FROM (SELECT body, application_sequence FROM publication_receipt
		UNION ALL SELECT '', application_sequence FROM publication_audit) WHERE application_sequence > ?`, sequence).Scan(&n, &bytes)
	all.add(receipts(n, bytes))
	return all, errors.Join(err, rows.Err(), names.Err())
}
