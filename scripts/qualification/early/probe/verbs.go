package main

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// fixtureRemote replicates the new database (Litestream's first sync), opens its lineage and creates the coordination
// record at the fixture's application sequence, with the image's receipt, only if none exists. A lineage that fails
// its check stops the run, with no record.
func fixtureRemote(st *runState, _ []string) (map[string]any, error) {
	txid, replicated, err := litestreamSync(st)
	if err != nil {
		return nil, err
	}
	if txid == 0 || replicated < txid {
		return nil, fmt.Errorf("initial sync replicated TXID %d of %d", replicated, txid)
	}
	o, err := st.objects()
	if err != nil {
		return nil, err
	}
	if err := openLineage(o, st, txid, source{st.sourcePath(), st.SourceSHA256, st.Lineage}); err != nil {
		return nil, st.stop(err)
	}
	rec := coordinationRecord(st, st.FixtureSeq, fmt.Sprintf("%016x", txid))
	if rec["receipt"], err = receipt(st, st.Published, nil); err != nil {
		return nil, err
	}
	b, err := encodeCoordination(rec)
	if err != nil {
		return nil, err
	}
	if code, err := o.put(coordinationKey, b, map[string]string{"If-None-Match": "*", "Content-Type": "application/json"}); err != nil || code != http.StatusOK {
		return nil, fmt.Errorf("coordination record create: status %d %v", code, err)
	}
	size, err := fileSize(st)
	if err != nil {
		return nil, err
	}
	return map[string]any{"generator": st.Generator, "seed": st.Seed, "litestream": litestreamVersion, "dbBytes": size, "lineage": st.Lineage,
		"txid": fmt.Sprintf("%016x", txid), "verification": "FULL", "image": st.Published.SHA256}, nil
}

func fileSize(st *runState) (int64, error) {
	db, err := openDB(filepath.Join(st.Dir, "q13.db"))
	if err != nil {
		return 0, err
	}
	defer db.Close()
	return dbSize(db)
}

// artifact RUN N KIND PAYLOAD_BYTES: upload command n's content-addressed payload, never over an existing
// object, and read it back.
func artifact(st *runState, a []string) (map[string]any, error) {
	v, err := counts([]string{a[0], a[2]})
	if err != nil {
		return nil, err
	}
	n, kind, size := v[0], a[1], v[1]
	if n < 1 || !contains(validKinds, kind) || size < 1 || size > maxObject {
		return nil, fmt.Errorf("artifact n %d kind %q of %d bytes is outside the contract", n, kind, size)
	}
	body := payload(st.Seed, int(n), kind, int(size))
	s := sha256.Sum256(body)
	sum := hex.EncodeToString(s[:])
	o, err := st.objects()
	if err != nil {
		return nil, err
	}
	if code, err := o.put("artifacts/"+sum, body, map[string]string{"If-None-Match": "*"}); err != nil || code != http.StatusOK {
		return nil, fmt.Errorf("artifact upload: status %d %v", code, err)
	}
	back, _, err := o.get("artifacts/" + sum)
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(back, body) {
		return nil, errors.New("artifact read-back differs from the upload")
	}
	if err := st.stage(&pending{N: n, Kind: kind, PayloadSha256: sum, PayloadBytes: size}); err != nil {
		return nil, err
	}
	return map[string]any{"payloadSha256": sum, "payloadBytes": size}, nil
}

// stage keeps the artifact that command n's commit records, in a file of its own, so that uploads of other
// commands do not touch it.
func (st *runState) stage(p *pending) error {
	b, _ := json.Marshal(p)
	return os.WriteFile(st.staged(p.N), b, 0o600)
}

func (st *runState) staged(n int64) string {
	return filepath.Join(st.Dir, fmt.Sprintf("pending-%d.json", n))
}

// beforeBegin runs just before commit begins its transaction; a test uses it to know commit has reached BEGIN.
var beforeBegin = func() {}

// commitTx commits an application transaction; a test puts an unclear commit here.
var commitTx = (*sql.Tx).Commit

// errUnclear is a commit that failed, so the command may or may not be in the database. The product must settle that
// from its database (ADR-0033); the probe stops instead, because its schedule allows no failed command.
var errUnclear = errors.New("commit failed, so whether the command committed is unclear")

const renewalType = "qualification.grant.renew"

// oneCommand stands for the published sequence on the one-command path, which does not track it.
const oneCommand = -1

// commandTypes is the command each P13 kind is: the record family it changes and how.
var commandTypes = map[string]string{"package-revision": "package_annotation.revise", "attempt-result": "worker_attempt.advance",
	"finding-review": "finding.triage", "target-reconciliation": "validation_target.reconcile", "renewal": renewalType}

// stateToken is the state the runner chains commands by: the content digest of the result of the last command
// that was not a renewal. A renewal is published in the same sequence space and leaves it where it was.
func stateToken(q interface {
	QueryRow(string, ...any) *sql.Row
}) (string, error) {
	var token string
	err := q.QueryRow(`SELECT r.content FROM application_transaction t JOIN command_result c ON c.id = t.command_id
		JOIN record_revision r ON r.record_id = c.id AND r.revision = c.revision WHERE c.command_type <> ? ORDER BY t.sequence DESC LIMIT 1`,
		renewalType).Scan(&token)
	return token, err
}

// commit RUN SEQ N: apply command n on the one-command path.
func commit(st *runState, a []string) (map[string]any, error) {
	v, err := counts(a)
	if err != nil {
		return nil, err
	}
	out, _, err := apply(st, v[0], v[1], oneCommand)
	return out, err
}

// apply commits command n (0: a renewal) as the runner's sequence seq, one application transaction after seq-1: a
// Verification Evidence record carrying the command's artifact reference, the domain change its kind makes, a
// Ledger event for each, and its command result. published is the last published application sequence, or
// oneCommand.
func apply(st *runState, seq, n, published int64) (map[string]any, *member, error) {
	kind, sum, size := "renewal", "none", int64(0)
	if n > 0 {
		var p pending
		if b, err := os.ReadFile(st.staged(n)); err != nil || json.Unmarshal(b, &p) != nil {
			return nil, nil, fmt.Errorf("command %d has no uploaded artifact (%v)", n, err)
		}
		kind, sum, size = p.Kind, p.PayloadSha256, p.PayloadBytes
	}
	db, err := openDB(filepath.Join(st.Dir, "q13.db"))
	if err != nil {
		return nil, nil, err
	}
	defer db.Close()
	beforeBegin()
	tx, err := db.Begin() // BEGIN IMMEDIATE (openDB): the write lock before the first read
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback()
	w, err := newWriter(tx, st.Seed, nil, randomID)
	if err != nil {
		return nil, nil, err
	}
	if w.seq != st.FixtureSeq+seq-1 {
		return nil, nil, fmt.Errorf("database is at sequence %d, not %d", w.seq-st.FixtureSeq, seq-1)
	}
	before, err := stateToken(tx)
	if err != nil {
		return nil, nil, err
	}
	w.begin(time.Now().UTC().Format(time.RFC3339Nano))
	if n > 0 {
		if err := change(st, w, kind, n, sum, size, published); err != nil {
			return nil, nil, err
		}
	}
	if err := w.end(commandTypes[kind], fmt.Sprintf("q13-run%d-n%d", st.Run, n), fmt.Sprintf("%s|%d|%d|%s|%s", kind, seq, n, sum, before)); err != nil {
		return nil, nil, err
	}
	after, err := stateToken(tx)
	if err != nil {
		return nil, nil, err
	}
	size, err = dbSize(tx)
	if err != nil {
		return nil, nil, err
	}
	if size > dbCeilingBytes {
		return nil, nil, fmt.Errorf("database would grow to %d bytes, over %d", size, dbCeilingBytes)
	}
	m := &member{Command: w.cmd}
	if m.Result, err = resultAt(tx, w.seq); err != nil {
		return nil, nil, err
	}
	if err := commitTx(tx); err != nil {
		return nil, nil, fmt.Errorf("%w: %v", errUnclear, err)
	}
	return map[string]any{"before": before, "after": after, "dbBytes": size}, m, nil
}

// change writes command n's records: its artifact's Verification Evidence and the next revision of one record of
// the family its kind changes, so no command is a no-op. On the group path (published is not oneCommand) at most
// two Worker Attempts are ever unfinished (P13), and none advances from a state that is not published yet.
func change(st *runState, w *writer, kind string, n int64, sum string, size, published int64) error {
	f := &fixture{w: w, seed: st.Seed}
	var integrated, req string
	var integratedRev int64
	if err := w.tx.QueryRow(`SELECT (SELECT id FROM project), (SELECT id FROM repository), (SELECT id FROM delivery_baseline),
		(SELECT min(id) FROM requirement), w.id, w.revision FROM work_item w WHERE w.state = 'INTEGRATED' ORDER BY w.id LIMIT 1`).Scan(
		&f.project, &f.repo, &f.baseline, &req, &integrated, &integratedRev); err != nil {
		return err
	}
	f.reqs = []string{req}
	artifact := map[string]any{"digest": sum, "size": size, "media_type": "application/octet-stream",
		"location": st.BucketRef + "/" + st.Prefix + "artifacts/" + sum, "access": "Factory replica credentials", "requirement": "REQUIRED",
		"retention": "Retained with the replica prefix"}
	evd := w.newID("evd")
	pick := func(q string) (string, error) {
		var id string
		if err := w.tx.QueryRow(q).Scan(&id); err != nil {
			return "", fmt.Errorf("%s: %w (%v)", kind, errNoCandidate, err)
		}
		return id, nil
	}
	if kind != "attempt-result" {
		if err := w.put(evidence(f, w, evd, "CI", "", integrated, integratedRev, artifact)); err != nil {
			return err
		}
	}
	switch kind {
	case "package-revision": // the next revision of an annotated Review Package, whose content is the artifact
		id, err := pick(fmt.Sprintf("SELECT id FROM package_annotation ORDER BY id LIMIT 1 OFFSET %d", (n-1)%annotations))
		if err != nil {
			return err
		}
		rec, err := w.current("package_annotation", id)
		if err != nil {
			return err
		}
		return w.revise(rec, func(r map[string]any) {
			p := r["package"].(map[string]any)
			p["revision"] = num(p["revision"]) + 1
			r["package_digest"], r["body"] = sum, fmt.Sprintf("Revised by command %d", n)
		})
	case "attempt-result": // one step of a Worker Attempt's lifecycle, with its evidence; a new attempt after a terminated one
		var id string
		var unfinished int
		if published == oneCommand {
			_ = w.tx.QueryRow("SELECT id FROM worker_attempt WHERE state <> 'TERMINATED' ORDER BY id LIMIT 1").Scan(&id)
		} else if err := w.tx.QueryRow("SELECT count(*) FROM worker_attempt WHERE state <> 'TERMINATED'").Scan(&unfinished); err != nil {
			return err
		} else if unfinished >= 2 {
			if err := w.tx.QueryRow(`SELECT a.id FROM worker_attempt a JOIN record_revision r ON r.record_id = a.id AND r.revision = a.revision
				WHERE a.state <> 'TERMINATED' AND r.application_sequence <= ? ORDER BY a.id LIMIT 1`, published).Scan(&id); err != nil {
				return fmt.Errorf("%s: %w (%v)", kind, errNoCandidate, err)
			}
		}
		if id == "" {
			var wi string
			var rev int64
			if err := w.tx.QueryRow(`SELECT id, revision FROM work_item WHERE state = 'READY' AND id NOT IN (SELECT work_item_id FROM work_item_dependency)
				AND id NOT IN (SELECT work_item_id FROM worker_attempt WHERE state <> 'TERMINATED') ORDER BY id LIMIT 1 OFFSET ?`, n%(50-int64(unfinished))).Scan(&wi, &rev); err != nil {
				return fmt.Errorf("%s: %w (%v)", kind, errNoCandidate, err)
			}
			att := w.newID("att") // the attempt before its evidence, which references it
			if err := w.put(attempt(w, att, w.newID("job"), wi, rev, "IMPLEMENTER", 1, "ADMITTED", []any{rref(evd, "verification_evidence", 1)})); err != nil {
				return err
			}
			return w.put(evidence(f, w, evd, "IMPLEMENTER", att, wi, rev, artifact))
		}
		rec, err := w.current("worker_attempt", id)
		if err != nil {
			return err
		}
		wi := rec["work_item"].(map[string]any)["id"].(string)
		var rev int64
		if err := w.tx.QueryRow("SELECT revision FROM work_item WHERE id = ?", wi).Scan(&rev); err != nil {
			return err
		}
		if err := w.put(evidence(f, w, evd, "IMPLEMENTER", id, wi, rev, artifact)); err != nil {
			return err
		}
		return w.revise(rec, func(r map[string]any) {
			r["state"] = map[string]string{"ADMITTED": "RUNNING", "RUNNING": "DRAINING", "DRAINING": "TERMINATED"}[r["state"].(string)]
			if r["state"] == "TERMINATED" {
				r["terminal_result"] = "COMPLETED"
			}
			e := rref(evd, "verification_evidence", 1)
			r["evidence"], r["outputs"] = append(list(r["evidence"]), e), append(list(r["outputs"]), e)
		})
	case "finding-review": // an untriaged Finding is held, with the artifact as its evidence
		id, err := pick("SELECT id FROM finding WHERE treatment = 'AWAITING_TRIAGE' ORDER BY id LIMIT 1")
		if err != nil {
			return err
		}
		rec, err := w.current("finding", id)
		if err != nil {
			return err
		}
		return w.revise(rec, func(r map[string]any) {
			r["treatment"], r["hold_reason"], r["reconsideration"] = "HELD", fmt.Sprintf("Held by command %d", n), "When its Work Item is next planned"
			r["evidence"] = append(list(r["evidence"]), artifact)
		})
	case "target-reconciliation": // a validated target's configuration is revised, so its old confidence no longer holds
		id, err := pick("SELECT id FROM validation_target WHERE state = 'VALIDATED' ORDER BY id LIMIT 1")
		if err != nil {
			return err
		}
		rec, err := w.current("validation_target", id)
		if err != nil {
			return err
		}
		return w.revise(rec, func(r map[string]any) {
			r["state"], r["configuration"] = "PENDING_VALIDATION", artifact
			delete(r, "evidence")
		})
	}
	return fmt.Errorf("unknown kind %q", kind)
}

// syncStep RUN SEQ: sync and wait for the remote, after checking the database is at SEQ. The replica may be
// ahead of the local TXID the sync reports, because Litestream writes to the database too (_litestream_seq) and
// can replicate its own transaction before the sync answers; it may not be behind. The TXID reported is the
// local one, which holds SEQ, and the restore step reads it back.
func syncStep(st *runState, a []string) (map[string]any, error) {
	v, err := counts(a)
	if err != nil {
		return nil, err
	}
	seq, _, _, err := localState(filepath.Join(st.Dir, "q13.db"))
	if err != nil {
		return nil, err
	}
	if seq != v[0] {
		return nil, fmt.Errorf("database is at sequence %d, not %d", seq, v[0])
	}
	txid, replicated, err := litestreamSync(st)
	if err != nil {
		return nil, err
	}
	if txid == 0 || replicated < txid {
		return nil, fmt.Errorf("replicated TXID %d is behind the local TXID %d", replicated, txid)
	}
	return map[string]any{"txid": fmt.Sprintf("%016x", txid), "lineage": st.Lineage}, nil
}

// localState reads a database's runner sequence (its application sequence past the fixture's), the fixture's
// last application sequence and the lineage its provenance record declares.
func localState(path string) (seq, fixtureSeq int64, lineage string, err error) {
	db, err := openDB(path)
	if err != nil {
		return 0, 0, "", err
	}
	defer db.Close()
	return readState(db)
}

func readState(db *sql.DB) (seq, fixtureSeq int64, lineage string, err error) {
	err = db.QueryRow(`SELECT (SELECT max(sequence) FROM application_transaction) - fixture_sequence, fixture_sequence, lineage
		FROM q13_fixture_provenance WHERE id = 1`).Scan(&seq, &fixtureSeq, &lineage)
	return seq, fixtureSeq, lineage, err
}

var txidShape = regexp.MustCompile(`^[0-9a-f]{16}$`)

// restore RUN SEQ TXID: restore exactly TXID from the remote into a new file and read it: integrity, the runner's
// sequence, the payload hash the command at that sequence recorded, and the lineage, which must be this run's in
// the restored database's provenance record and in the coordination record's replica identity.
func restore(st *runState, a []string) (map[string]any, error) {
	v, err := counts(a[:1])
	if err != nil {
		return nil, err
	}
	if !txidShape.MatchString(a[1]) {
		return nil, fmt.Errorf("TXID %q is not 16 lowercase hex digits", a[1])
	}
	o, err := st.objects()
	if err != nil {
		return nil, err
	}
	body, _, err := o.get(coordinationKey)
	if err != nil {
		return nil, err
	}
	co, err := decodeCoordination(body)
	if err != nil {
		return nil, err
	}
	out := filepath.Join(st.Dir, fmt.Sprintf("restore-%d.db", v[0]))
	defer func() {
		for _, s := range []string{"", "-wal", "-shm"} {
			_ = os.Remove(out + s)
		}
	}()
	restored, err := stockRestore(st, a[1], out)
	if err != nil {
		return nil, err
	}
	db, err := openDB(out)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	integrity := ""
	if err := db.QueryRow("PRAGMA integrity_check").Scan(&integrity); err != nil {
		return nil, err
	}
	seq, fixtureSeq, lineage, err := readState(db)
	if err != nil {
		return nil, err
	}
	switch {
	case integrity != "ok":
	case lineage != st.Lineage:
		integrity = "lineage " + lineage
	case co.Replica.Lineage != st.Lineage:
		integrity = "coordination record lineage " + co.Replica.Lineage
	}
	sum, err := payloadAt(db, fixtureSeq+seq)
	return map[string]any{"restoreTxid": restored, "restoredSeq": seq, "restoredPayloadSha256": sum, "integrity": integrity}, err
}

// payloadAt is the artifact digest that the command at an application sequence recorded, or "none" for a renewal.
func payloadAt(db *sql.DB, seq int64) (string, error) {
	sum := "none"
	err := db.QueryRow(`SELECT e.artifact_digest FROM verification_evidence e JOIN record_revision r ON r.record_id = e.id AND r.revision = e.revision
		WHERE r.application_sequence = ?`, seq).Scan(&sum)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return sum, err
}

// stockRestore has Litestream restore exactly txid from the remote into the new file out, and returns the TXID it
// says it restored. Its requests name the step that st holds.
func stockRestore(st *runState, txid, out string) (string, error) {
	cmd := exec.Command(st.Litestream, "restore", "-config", filepath.Join(st.Dir, "litestream.yml"), "-txid", txid, "-o", out, "-json", filepath.Join(st.Dir, "q13.db"))
	cmd.Env, cmd.Dir = []string{"PATH=/usr/bin:/bin", "HOME=" + st.Dir, "PROBE_STEP=" + st.step}, st.Dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("litestream restore: %v: %s", err, strings.TrimSpace(stderr.String()))
	}
	var res struct {
		TXID string `json:"txid"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &res); err != nil {
		return "", fmt.Errorf("litestream restore output: %v", err)
	}
	return res.TXID, nil
}

// cas RUN SEQ TXID: move the coordination record from SEQ-1 to (SEQ, TXID) on the one-command path, with no receipt.
func cas(st *runState, a []string) (map[string]any, error) {
	seq, _, err := frontier(a)
	if err != nil {
		return nil, err
	}
	got, err := update(st, seq-1, seq, a[1], nil)
	if err != nil {
		return nil, err
	}
	return map[string]any{"casSeq": got.Sequence - st.FixtureSeq, "casTxid": got.Position.TXID}, nil
}

// frontier parses the SEQ TXID arguments.
func frontier(a []string) (seq int64, txid uint64, err error) {
	v, err := counts(a[:1])
	if err != nil {
		return 0, 0, err
	}
	if !txidShape.MatchString(a[1]) {
		return 0, 0, fmt.Errorf("TXID %q is not 16 lowercase hex digits", a[1])
	}
	txid, err = strconv.ParseUint(a[1], 16, 64)
	return v[0], txid, err
}

// update moves the coordination record from sequence from to seq at txid with If-Match on the ETag it read, then
// reads it back. A lost race or any other answer fails the step; nothing retries. A group's update has a receipt
// r, and then the record it replaces and the one it reads back must carry theirs too.
func update(st *runState, from, seq int64, txid string, r map[string]any) (*coordination, error) {
	o, err := st.objects()
	if err != nil {
		return nil, err
	}
	body, etag, err := o.get(coordinationKey)
	if err != nil {
		return nil, err
	}
	cur, err := decodeCoordination(body)
	if err != nil || cur.Sequence != st.FixtureSeq+from || cur.Replica.Lineage != st.Lineage || cur.Factory.ID != st.Factory || etag == "" {
		return nil, fmt.Errorf("coordination record is %s (ETag %q, %v), not sequence %d of this run", body, etag, err, from)
	}
	rec := coordinationRecord(st, st.FixtureSeq+seq, txid)
	if r != nil {
		if cur.Receipt == nil || cur.Receipt.Image != st.Published.SHA256 {
			return nil, fmt.Errorf("coordination record %s has no receipt of the published image %s", body, st.Published.SHA256)
		}
		rec["receipt"] = r
	}
	next, err := encodeCoordination(rec)
	if err != nil {
		return nil, err
	}
	if code, err := o.put(coordinationKey, next, map[string]string{"If-Match": etag, "Content-Type": "application/json"}); err != nil || code != http.StatusOK {
		return nil, fmt.Errorf("coordination record CAS: status %d %v", code, err)
	}
	if body, _, err = o.get(coordinationKey); err != nil {
		return nil, err
	}
	got, err := decodeCoordination(body)
	if err != nil || got.Replica.Lineage != st.Lineage || got.Factory.ID != st.Factory || r != nil && !bytes.Equal(body, next) {
		return nil, fmt.Errorf("coordination record read-back %s (%v)", body, err)
	}
	return got, nil
}
