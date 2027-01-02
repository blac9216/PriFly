package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

// Pending is one committed command.
type Pending struct {
	Command  string
	Sequence int64
}

// After returns the committed commands with a sequence above after, in order.
func (d *DB) After(ctx context.Context, after int64) (out []Pending, err error) {
	rows, err := d.read.QueryContext(ctx, "SELECT command_id, sequence FROM application_transaction WHERE sequence > ? ORDER BY sequence", after)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var p Pending
		if err := rows.Scan(&p.Command, &p.Sequence); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// Copy writes a copy of the database, as it is now, to a new file at path. Like the database,
// only its owner can read it. If it fails, it leaves nothing of the copy.
func (d *DB) Copy(ctx context.Context, path string) error { return copyTo(ctx, d.read, path) }

// Copy is DB.Copy, of what v reads. SQLite makes no copy on a connection that may only query, as an image's.
func (v *View) Copy(ctx context.Context, path string) error {
	c, err := v.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer c.Close()
	if _, err := c.ExecContext(ctx, "PRAGMA query_only(0)"); err != nil {
		return err
	}
	defer c.ExecContext(context.WithoutCancel(ctx), "PRAGMA query_only(1)") // others use this connection again
	return copyTo(ctx, c, path)
}

func copyTo(ctx context.Context, db interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, path string) error {
	path, err := absolute(path) // SQLite would read "file:x" and ":memory:" in its own way
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if err = f.Close(); err == nil {
		_, err = db.ExecContext(ctx, "VACUUM INTO ?", path) // it accepts an empty file
	}
	if err != nil {
		os.Remove(path)
		os.Remove(path + "-journal") // SQLite leaves it when it can't write
	}
	return err
}

// View reads one file that no writer has open: a copy of the database at one sequence.
type View struct {
	db       *sql.DB
	path     string
	sequence int64
	factory  string
}

// OpenView opens the copy at path, after the checks that Open makes.
func OpenView(ctx context.Context, path string) (*View, error) {
	p, err := approved()
	if err != nil {
		return nil, err
	}
	return p.openView(ctx, path)
}

func (p profile) openView(ctx context.Context, path string) (*View, error) {
	db, err := p.connect(path, "ro", "delete")
	if err != nil {
		return nil, err
	}
	v := &View{db: db, path: path}
	if err = errors.Join(p.checkDriver(), p.checkContents(ctx, db, &v.factory)); err == nil {
		err = db.QueryRowContext(ctx, "SELECT coalesce(max(sequence), 0) FROM application_transaction").Scan(&v.sequence)
	}
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("open copy %q: %w", path, err)
	}
	return v, nil
}

// Now runs f on the database itself, with what was committed and isn't published. Nothing may be written until f
// returns, and f may not discard, close or keep what it gets. Only the lane calls it.
func (d *DB) Now(ctx context.Context, f func(*View) error) error {
	v := &View{db: d.read}
	if err := d.read.QueryRowContext(ctx, "SELECT coalesce(max(sequence), 0) FROM application_transaction").Scan(&v.sequence); err != nil {
		return err
	}
	return f(v)
}

// Discard closes the copy and deletes its file.
func (v *View) Discard() error { return errors.Join(v.db.Close(), os.Remove(v.path)) }

// Sequence is the last application sequence in the copy.
func (v *View) Sequence() int64 { return v.sequence }

// Factory is the ID of the Factory that the copy belongs to.
func (v *View) Factory() string { return v.factory }

// Size is the size of the published database, in bytes.
func (v *View) Size() (n int64, err error) {
	return n, v.db.QueryRow("SELECT page_count * page_size FROM pragma_page_count, pragma_page_size").Scan(&n)
}

// Result returns the stored result of a command, and whether there is one.
func (v *View) Result(ctx context.Context, command string) (Stored, bool, error) {
	return stored(ctx, v.db, command)
}

// Record returns the bytes of a record's current revision, and whether there is one.
func (v *View) Record(ctx context.Context, id string) (b []byte, found bool, err error) {
	err = v.db.QueryRowContext(ctx, `SELECT c.bytes FROM record_revision r JOIN record_content c ON c.digest = r.content
		WHERE r.record_id = ? ORDER BY r.revision DESC LIMIT 1`, id).Scan(&b)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	return b, err == nil, err
}

// Revision returns the bytes of one exact revision. One that is missing is an error.
func (v *View) Revision(ctx context.Context, r Ref) (b []byte, err error) {
	err = v.db.QueryRowContext(ctx, `SELECT c.bytes FROM record_revision r JOIN record_content c ON c.digest = r.content
		WHERE r.record_id = ? AND r.revision = ?`, r.ID, r.Revision).Scan(&b)
	return b, err
}

// Filed returns the digest that the saved packages list for a file's revision, as a file or as an evaluation. It is empty if none does.
func (v *View) Filed(ctx context.Context, id string, revision int64) (digest string, err error) {
	err = v.db.QueryRowContext(ctx, `SELECT coalesce(min(f.value ->> '$.source.digest'), '') FROM review_package p
		JOIN record_revision r ON r.record_id = p.id AND r.revision = p.revision JOIN record_content c ON c.digest = r.content,
		json_each(json_array(json(CAST(c.bytes AS TEXT)) -> '$.files', json(CAST(c.bytes AS TEXT)) -> '$.evaluations')) l, json_each(l.value) f
		WHERE f.value ->> '$.source.id' = ? AND f.value ->> '$.source.revision' = ?`, id, revision).Scan(&digest)
	return digest, err
}

// Repository returns the ID of a project's repository, by its owner's and its own name, and "" if there is none.
func (v *View) Repository(ctx context.Context, project, owner, name string) (id string, err error) {
	err = v.db.QueryRowContext(ctx, `SELECT coalesce(max(p.id), '') FROM repository p JOIN record_revision r ON r.record_id = p.id AND r.revision = p.revision
		JOIN record_content c ON c.digest = r.content WHERE p.project_id = ? AND CAST(c.bytes AS TEXT) ->> '$.owner_name' = ? AND CAST(c.bytes AS TEXT) ->> '$.repository_name' = ?`,
		project, owner, name).Scan(&id)
	return id, err
}

// Releases returns the releases of an Initiative that the owner confirmed here, the last first, and the
// IDs of those that another one replaced.
func (v *View) Releases(ctx context.Context, initiative string) (out [][]byte, replaced map[string]bool, err error) {
	rows, err := v.db.QueryContext(ctx, `SELECT c.bytes, coalesce(p.replaces_id, '') FROM phase_release p JOIN record_revision r ON r.record_id = p.id
		JOIN record_content c ON c.digest = r.content WHERE p.initiative_id = ? ORDER BY r.application_sequence DESC`, initiative)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	replaced = map[string]bool{}
	for rows.Next() {
		var b []byte
		var old string
		if err := rows.Scan(&b, &old); err != nil {
			return nil, nil, err
		}
		out, replaced[old] = append(out, b), true
	}
	return out, replaced, rows.Err()
}

// Packages returns the IDs of the Review Packages, in the order in which they were saved.
func (v *View) Packages(ctx context.Context) (out []string, err error) {
	var ids string
	err = v.db.QueryRowContext(ctx, `SELECT coalesce(group_concat(id, ' '), '') FROM (SELECT p.id FROM review_package p
		JOIN record_revision r ON r.record_id = p.id AND r.revision = 1 ORDER BY r.application_sequence, p.id)`).Scan(&ids)
	return strings.Fields(ids), err
}

// Unasked says whether an action is the last one about a package's release, and no question ever named it.
func (v *View) Unasked(ctx context.Context, pkg, action string) (yes bool, err error) {
	return yes, v.db.QueryRowContext(ctx, `SELECT ?2 = (SELECT a.id FROM owner_action a JOIN record_revision r ON r.record_id = a.id AND r.revision = a.revision JOIN record_content c
		ON c.digest = r.content WHERE json_extract(CAST(c.bytes AS TEXT), '$.package.id') = ?1 ORDER BY r.application_sequence DESC LIMIT 1)
		AND NOT EXISTS (SELECT 1 FROM attention_item WHERE owner_action_id = ?2)`, pkg, action).Scan(&yes)
}

// Blocking returns the IDs, joined by spaces, of the unresolved Findings that block one of these records, or that are
// about one and ask for more than a later improvement. A plan's records bring those that only they name: requirements,
// constraints and implementation envelopes, and each Work Item's verification plan and dependencies.
func (v *View) Blocking(ctx context.Context, records []any) (ids string, err error) {
	list, _ := json.Marshal(records)
	return ids, v.db.QueryRowContext(ctx, `WITH given AS (SELECT json_extract(value, '$.id') AS id, json_extract(value, '$.revision') AS revision FROM json_each(?)),
		these AS (SELECT id FROM given
			UNION SELECT json_extract(t.value, '$.id') FROM given g JOIN record_revision r ON r.record_id = g.id AND r.revision = g.revision JOIN record_content c ON c.digest = r.content, json_tree(CAST(c.bytes AS TEXT)) t WHERE t.type = 'object' AND json_extract(t.value, '$.kind') IN ('requirement', 'constraint', 'implementation_envelope')
			UNION SELECT id FROM verification_plan WHERE work_item_id IN (SELECT id FROM given) UNION SELECT id FROM work_item_dependency WHERE work_item_id IN (SELECT id FROM given))
		SELECT coalesce(group_concat(f.id, ' '), '') FROM finding f JOIN record_revision r ON r.record_id = f.id AND r.revision = f.revision JOIN record_content c ON c.digest = r.content
		WHERE f.treatment <> 'RESOLVED' AND (f.proposal <> 'FOLLOW_UP' AND f.subject_id IN these
			OR EXISTS (SELECT 1 FROM json_each(CAST(c.bytes AS TEXT), '$.blocks') b WHERE json_extract(b.value, '$.id') IN these))`, string(list)).Scan(&ids)
}

// Prerequisites returns the IDs of the Work Items that one depends on.
func (v *View) Prerequisites(ctx context.Context, item string) (ids []string, err error) {
	var joined string
	err = v.db.QueryRowContext(ctx, "SELECT coalesce(group_concat(prerequisite_id, ' '), '') FROM work_item_dependency WHERE work_item_id = ?", item).Scan(&joined)
	return strings.Fields(joined), err
}

// Binding returns the bytes of a Worker Attempt's current binding, and whether it has one. One
// whose record is missing is an error.
func (v *View) Binding(ctx context.Context, attempt string) (b []byte, found bool, err error) {
	return v.of(ctx, "attempt_binding", "a.worker_attempt_id = ?", attempt)
}

// Candidate returns the bytes of the first that was judged of a Worker Attempt's result, and whether it was.
func (v *View) Candidate(ctx context.Context, attempt string) (b []byte, found bool, err error) {
	return v.of(ctx, "candidate", "a.updates_id IS NULL AND a.worker_attempt_id = ?", attempt)
}

// Unjudged returns the IDs of the Worker Attempts that completed for a Work Item that is being implemented, and whose
// result is not judged.
func (v *View) Unjudged(ctx context.Context) (attempts [][]byte, err error) {
	return v.records(ctx, `SELECT a.id FROM worker_attempt a JOIN work_item w ON w.id = a.work_item_id WHERE a.terminal_result = 'COMPLETED'
		AND w.state = 'IMPLEMENTING' AND a.id NOT IN (SELECT worker_attempt_id FROM candidate) ORDER BY a.id`)
}

// Admitted returns the bytes of the candidate that was admitted last for a Work Item, and whether there is one.
func (v *View) Admitted(ctx context.Context, item string) (b []byte, found bool, err error) {
	return v.of(ctx, "candidate", "a.verdict = 'ADMITTED' AND a.work_item_id = ? ORDER BY r.application_sequence DESC LIMIT 1", item)
}

// Certificate returns the bytes of the last Acceptance Certificate of a Work Item, and whether it has one.
func (v *View) Certificate(ctx context.Context, item string) (b []byte, found bool, err error) {
	return v.of(ctx, "acceptance_certificate", "a.work_item_id = ? ORDER BY r.application_sequence DESC LIMIT 1", item)
}

// ActiveBlockers returns the IDs of the active blockers of a Work Item.
func (v *View) ActiveBlockers(ctx context.Context, item string) ([][]byte, error) {
	return v.records(ctx, "SELECT id FROM work_item_blocker WHERE state = 'ACTIVE' AND work_item_id = ? ORDER BY id", item)
}

const open = `SELECT f.id FROM finding f JOIN record_revision r ON r.record_id = f.id AND r.revision = f.revision JOIN record_content c ON c.digest = r.content
	WHERE f.proposal <> 'FOLLOW_UP' AND f.treatment <> 'RESOLVED' AND ifnull(f.work_item_id, f.subject_id) = ?1`

// Open returns the IDs of the open Findings that ask a Work Item for more than a follow-up. One that names no Work Item
// belongs to the one that it is about.
func (v *View) Open(ctx context.Context, item string) ([][]byte, error) {
	return v.records(ctx, open+" ORDER BY f.id", item)
}

// Unsettled returns those of Open that keep a certificate from counting. One that asks for another plan, and that a released
// plan gave to this very Work Item, doesn't: the merge is part of what settles it.
func (v *View) Unsettled(ctx context.Context, item string) ([][]byte, error) {
	return v.records(ctx, open+` AND NOT (f.proposal = 'PLANNING_CHANGE'
		AND EXISTS (SELECT 1 FROM json_each(CAST(c.bytes AS TEXT), '$.links') l WHERE json_extract(l.value, '$.id') = ?1)) ORDER BY f.id`, item)
}

// Attempts returns the IDs of a Work Item's Worker Attempts, in the order in which they were admitted.
func (v *View) Attempts(ctx context.Context, item string) ([][]byte, error) {
	return v.records(ctx, "SELECT a.id FROM worker_attempt a JOIN record_revision r ON r.record_id = a.id AND r.revision = 1 WHERE a.work_item_id = ? ORDER BY r.application_sequence, a.id", item)
}

// Unreviewed returns the IDs of the Worker Attempts that completed for a Work Item in review, and whose result became no review,
// complete or not.
func (v *View) Unreviewed(ctx context.Context) (attempts [][]byte, err error) {
	return v.records(ctx, `SELECT a.id FROM worker_attempt a JOIN work_item w ON w.id = a.work_item_id WHERE a.terminal_result = 'COMPLETED' AND w.state = 'IN_REVIEW'
		AND a.id NOT IN (SELECT review_attempt_id FROM review_result UNION ALL SELECT worker_attempt_id FROM incomplete_review) ORDER BY a.id`)
}

// Review returns the bytes of what a Worker Attempt's review became, a Review Result or an incomplete one, and whether it is judged.
func (v *View) Review(ctx context.Context, attempt string) (b []byte, found bool, err error) {
	if b, found, err = v.of(ctx, "review_result", "a.review_attempt_id = ?", attempt); err != nil || found {
		return b, found, err
	}
	return v.of(ctx, "incomplete_review", "a.worker_attempt_id = ?", attempt)
}

// Merges returns the IDs of the provider obligations that rest on a certificate of a Work Item, but for those that are proved
// not to have happened.
func (v *View) Merges(ctx context.Context, item string) ([][]byte, error) {
	return v.records(ctx, `SELECT o.id FROM provider_obligation o JOIN record_revision r ON r.record_id = o.id AND r.revision = o.revision JOIN record_content c ON c.digest = r.content
		JOIN acceptance_certificate a ON a.id = json_extract(CAST(c.bytes AS TEXT), '$.source.id') WHERE o.step <> 'FAILED' AND a.work_item_id = ? ORDER BY o.id`, item)
}

// Rounds is the last round of review that a Work Item had, or 0.
func (v *View) Rounds(ctx context.Context, item string) (n int64, err error) {
	err = v.db.QueryRowContext(ctx, "SELECT ifnull(max(round), 0) FROM review_result WHERE work_item_id = ?", item).Scan(&n)
	return n, err
}

// Launch returns the bytes of a Worker Attempt's last launch step, and whether it was claimed.
func (v *View) Launch(ctx context.Context, attempt string) (b []byte, found bool, err error) {
	return v.of(ctx, "attempt_launch", "a.worker_attempt_id = ?", attempt)
}

// Launches returns the IDs of the Worker Attempts that were claimed and still hold their Linux user.
func (v *View) Launches(ctx context.Context) (attempts [][]byte, err error) {
	return v.records(ctx, "SELECT worker_attempt_id FROM attempt_launch WHERE step <> 'RELEASED' ORDER BY worker_attempt_id")
}

// WorkerContainers returns the bytes of every container in the Workers' own engine that is not proved gone, by its ID here.
func (v *View) WorkerContainers(ctx context.Context) ([][]byte, error) {
	return v.records(ctx, "SELECT c.bytes FROM worker_container w JOIN record_revision r ON r.record_id = w.id AND r.revision = w.revision JOIN record_content c ON c.digest = r.content WHERE w.step <> 'RETIRED' ORDER BY w.id")
}

// Attention returns the bytes of the open attention item of a condition, and whether there is one.
func (v *View) Attention(ctx context.Context, condition string) (b []byte, found bool, err error) {
	return v.of(ctx, "attention_item", "a.state = 'OPEN' AND a.condition = ?", condition)
}

// Testing returns the ID of the Validation Run of exactly this target revision that is queued or running, or "" if there is none.
func (v *View) Testing(ctx context.Context, target Ref) (run string, err error) {
	return run, v.db.QueryRowContext(ctx, `SELECT coalesce(min(r.id), '') FROM validation_run_target t JOIN validation_run r ON r.id = t.validation_run_id
		WHERE t.target_id = ? AND t.target_revision = ? AND r.step IN ('QUEUED', 'RUNNING')`, target.ID, target.Revision).Scan(&run)
}

// Sizes returns the bytes of the size statements about a Work Item, in the order they were saved, without those of attempts
// that were saved at the sequence since or before.
func (v *View) Sizes(ctx context.Context, item string, since int64) (out [][]byte, err error) {
	return v.records(ctx, `SELECT c.bytes FROM attempt_report a JOIN record_revision r ON r.record_id = a.id
		JOIN record_content c ON c.digest = r.content JOIN record_revision f ON f.record_id = a.worker_attempt_id AND f.revision = 1
		WHERE a.work_item_id = ? AND f.application_sequence > ? ORDER BY r.application_sequence`, item, since)
}

// Reports counts an attempt's saved reports of one type.
func (v *View) Reports(ctx context.Context, attempt, kind string) (n int, err error) {
	return n, v.db.QueryRowContext(ctx, "SELECT count(*) FROM attempt_report WHERE worker_attempt_id = ? AND report_type = ?", attempt, kind).Scan(&n)
}

// Began returns the sequence that first saved a Worker Attempt, and whether a candidate of its Work Item was admitted.
func (v *View) Began(ctx context.Context, attempt string) (at int64, admitted bool, err error) {
	err = v.db.QueryRowContext(ctx, `SELECT r.application_sequence, EXISTS (SELECT 1 FROM candidate c WHERE c.work_item_id = a.work_item_id AND c.verdict = 'ADMITTED')
		FROM worker_attempt a JOIN record_revision r ON r.record_id = a.id AND r.revision = 1 WHERE a.id = ?`, attempt).Scan(&at, &admitted)
	return at, admitted, err
}

// Early returns the IDs of the Worker Attempts for a Work Item whose first code came before a size statement, the first one first.
func (v *View) Early(ctx context.Context, item string) (attempts [][]byte, err error) {
	return v.records(ctx, `SELECT a.id FROM worker_attempt a JOIN record_revision f ON f.record_id = a.id AND f.revision = 1
		JOIN record_revision r ON r.record_id = a.id AND r.revision = a.revision JOIN record_content c ON c.digest = r.content
		WHERE a.work_item_id = ? AND json_extract(CAST(c.bytes AS TEXT), '$.first_code') = 'BEFORE_STATEMENT' ORDER BY f.application_sequence, a.id`, item)
}

// Untouched says whether the folder that a Worker Attempt gave back is known to hold no code of its own: a commit and nothing more,
// and that one is from, or what an earlier attempt for the same Work Item left.
func (v *View) Untouched(ctx context.Context, attempt, from string) (is bool, err error) {
	return is, v.db.QueryRowContext(ctx, `WITH had AS (SELECT a.id, f.application_sequence AS began, CAST(c.bytes AS TEXT) ->> '$.left.commit' AS held, CAST(c.bytes AS TEXT) ->> '$.left.uncommitted' AS more
			FROM worker_attempt a JOIN record_revision f ON f.record_id = a.id AND f.revision = 1 JOIN record_revision r ON r.record_id = a.id AND r.revision = a.revision
			JOIN record_content c ON c.digest = r.content WHERE a.work_item_id = (SELECT work_item_id FROM worker_attempt WHERE id = ?1))
		SELECT EXISTS (SELECT 1 FROM had n LEFT JOIN had e ON e.began < n.began AND e.held = n.held WHERE n.id = ?1 AND n.more = 0 AND (n.held = ?2 OR e.id IS NOT NULL))`, attempt, from).Scan(&is)
}

// TooLarge says whether a size statement of a Worker Attempt ever opened a blocker, also one that is cleared.
func (v *View) TooLarge(ctx context.Context, attempt string) (is bool, err error) {
	err = v.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM attempt_report p JOIN work_item_blocker b ON b.work_item_id = p.work_item_id
		JOIN record_revision r ON r.record_id = b.id AND r.revision = 1 JOIN record_content c ON c.digest = r.content
		WHERE p.worker_attempt_id = ? AND json_extract(CAST(c.bytes AS TEXT), '$.cause.id') = p.id)`, attempt).Scan(&is)
	return is, err
}

// LastRelease is the sequence of the last execution release that the owner confirmed here, for whatever Work Items, or 0.
func (v *View) LastRelease(ctx context.Context) (at int64, err error) {
	err = v.db.QueryRowContext(ctx, `SELECT coalesce(max(r.application_sequence), 0) FROM phase_release p JOIN record_revision r ON r.record_id = p.id
		JOIN record_content c ON c.digest = r.content WHERE p.owner_action_id IS NOT NULL AND json_extract(CAST(c.bytes AS TEXT), '$.phase') = 'EXECUTION'`).Scan(&at)
	return at, err
}

// Blockers returns the bytes of a Work Item's active blockers, by their ID.
func (v *View) Blockers(ctx context.Context, item string) (out [][]byte, err error) {
	return v.records(ctx, `SELECT c.bytes FROM work_item_blocker a JOIN record_revision r ON r.record_id = a.id AND r.revision = a.revision
		JOIN record_content c ON c.digest = r.content WHERE a.work_item_id = ? AND a.state = 'ACTIVE' ORDER BY a.id`, item)
}

// worked is an active blocker b of a Work Item that a Worker's report opened, with its content c. Other blockers name another cause.
const worked = ` work_item_blocker b JOIN record_revision r ON r.record_id = b.id AND r.revision = b.revision JOIN record_content c ON c.digest = r.content
	WHERE coalesce(json_extract(CAST(c.bytes AS TEXT), '$.cause.kind'), 'attempt_report') = 'attempt_report' `

// cancelled says that a blocker b's Work Item is.
const cancelled = " EXISTS (SELECT 1 FROM work_item w WHERE w.id = b.work_item_id AND w.state = 'CANCELLED') "

// EndedBlocked returns the IDs of the attempts that ended after a blocker that nothing came of yet: neither a blocker of their Work Item, nor
// an attention item if they have none.
// The caller reads their results, because SQLite's JSON functions stop at 1,000 levels, and one message with more fails the whole query.
func (v *View) EndedBlocked(ctx context.Context) (attempts [][]byte, err error) {
	return v.records(ctx, `SELECT a.id FROM worker_attempt a WHERE a.state = 'TERMINATED'
		AND EXISTS (SELECT 1 FROM attempt_report p WHERE p.worker_attempt_id = a.id AND p.report_type = 'BLOCKER')
		AND NOT EXISTS (SELECT 1 FROM attention_item i WHERE i.condition = 'worker_attempt/' || a.id)
		AND NOT EXISTS (SELECT 1 FROM work_item_blocker b JOIN record_revision r ON r.record_id = b.id JOIN record_content c ON c.digest = r.content
			WHERE b.work_item_id = a.work_item_id AND json_extract(CAST(c.bytes AS TEXT), '$.provenance.worker_attempt.id') = a.id
			AND json_extract(CAST(c.bytes AS TEXT), '$.cause') IS NULL) ORDER BY a.id`)
}

// Stopped returns the bytes of the messages with an attempt's blockers, in the order they were saved.
func (v *View) Stopped(ctx context.Context, attempt string) (out [][]byte, err error) {
	return v.records(ctx, `SELECT m.bytes FROM attempt_report p JOIN record_revision r ON r.record_id = p.id JOIN artifact_blob m ON m.digest = p.message_digest
		WHERE p.worker_attempt_id = ? AND p.report_type = 'BLOCKER' ORDER BY r.application_sequence`, attempt)
}

// OpenedByWorkers returns the bytes of every active blocker that a Worker's report opened, by its ID. Nobody is asked about work
// that is cancelled.
func (v *View) OpenedByWorkers(ctx context.Context) (out [][]byte, err error) {
	return v.records(ctx, "SELECT c.bytes FROM"+worked+"AND b.state = 'ACTIVE' AND NOT "+cancelled+" ORDER BY b.id")
}

// Raised says whether a condition ever had an attention item, and whether one is open.
func (v *View) Raised(ctx context.Context, condition string) (ever, open bool, err error) {
	return ever, open, v.db.QueryRowContext(ctx, "SELECT count(*) > 0, coalesce(max(state = 'OPEN'), 0) FROM attention_item WHERE condition = ?", condition).Scan(&ever, &open)
}

// Pieces returns the IDs of the Work Items that were cut from one.
func (v *View) Pieces(ctx context.Context, item string) (ids [][]byte, err error) {
	return v.records(ctx, `SELECT w.id FROM work_item w JOIN record_revision r ON r.record_id = w.id AND r.revision = w.revision JOIN record_content c ON c.digest = r.content
		WHERE json_extract(CAST(c.bytes AS TEXT), '$.divided_from.id') = ? ORDER BY w.id`, item)
}

// StuckOver returns the conditions of the open attention items whose blocker is cleared or whose work is cancelled.
func (v *View) StuckOver(ctx context.Context) (conditions [][]byte, err error) {
	return v.records(ctx, `SELECT i.condition FROM attention_item i JOIN work_item_blocker b ON i.condition = 'work_item_blocker/' || b.id
		WHERE i.state = 'OPEN' AND (b.state = 'CLEARED' OR `+cancelled+`) ORDER BY i.condition`)
}

// Later returns, for each open attention item about an attempt with no Work Item, the attempts on the same subject that were saved later and
// ended, at that revision or a newer one: the item's condition, a space and the attempt's ID.
func (v *View) Later(ctx context.Context) (pairs [][]byte, err error) {
	return v.records(ctx, `SELECT i.condition || ' ' || a.id FROM attention_item i JOIN worker_attempt was ON i.condition = 'worker_attempt/' || was.id
		JOIN worker_attempt a ON a.subject_id = was.subject_id AND a.subject_revision >= was.subject_revision
		WHERE i.state = 'OPEN' AND a.state = 'TERMINATED'
		AND (SELECT min(application_sequence) FROM record_revision WHERE record_id = a.id) > (SELECT min(application_sequence) FROM record_revision WHERE record_id = was.id)
		ORDER BY 1`)
}

func (v *View) of(ctx context.Context, table, where, key string) (b []byte, found bool, err error) {
	err = v.db.QueryRowContext(ctx, `SELECT c.bytes FROM `+table+` a LEFT JOIN record_revision r ON r.record_id = a.id AND r.revision = a.revision
		LEFT JOIN record_content c ON c.digest = r.content WHERE `+where, key).Scan(&b)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	} else if err == nil && b == nil {
		err = errors.New("its record is missing")
	}
	return b, err == nil, err
}

// UserHeld says whether an attempt's launch holds the Linux user.
func (v *View) UserHeld(ctx context.Context, user int64) (held bool, err error) {
	return held, v.db.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM attempt_launch WHERE user = ? AND step <> 'RELEASED')", user).Scan(&held)
}

// Proved says whether a record needs the external artifact at location already. A place holds one artifact for ever.
func (v *View) Proved(ctx context.Context, location string) (proved bool, err error) {
	err = v.db.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM artifact WHERE location = ?)", location).Scan(&proved)
	return proved, err
}

// History returns the bytes of every provider obligation that a conflict scope had, the one that changed last first.
func (v *View) History(ctx context.Context, conflict string) ([][]byte, error) {
	return v.records(ctx, "SELECT c.bytes FROM provider_obligation o JOIN record_revision r ON r.record_id = o.id AND r.revision = o.revision JOIN record_content c ON c.digest = r.content WHERE o.conflict = ? ORDER BY r.application_sequence DESC", conflict)
}

// Pushes adds up what the pushes to a target take, as their payloads say. A failed one takes nothing, and one that arrived
// counts only if it was prepared after since. known is false if one of them doesn't say how much.
func (v *View) Pushes(ctx context.Context, profile, target string, since int64) (sum int64, known bool, err error) {
	return sum, known, v.db.QueryRowContext(ctx, `WITH push AS (SELECT json_extract(json_extract(CAST(c.bytes AS TEXT), '$.payload'), '$.pack') AS says
			FROM provider_obligation o JOIN record_revision r ON r.record_id = o.id AND r.revision = 1 JOIN record_content c ON c.digest = r.content
			WHERE o.step <> 'FAILED' AND (o.step <> 'SUCCEEDED' OR r.application_sequence > ?3)
				AND json_extract(CAST(c.bytes AS TEXT), '$.profile.name') = ?1 AND json_extract(CAST(c.bytes AS TEXT), '$.target') = ?2)
		SELECT coalesce(sum(size), 0), count(*) = count(size) FROM (SELECT CASE WHEN typeof(says) = 'integer' AND says > 0 THEN says END AS size FROM push)`, profile, target, since).Scan(&sum, &known)
}

// Body returns the exact bytes that the database holds under digest.
func (v *View) Body(ctx context.Context, digest string) (b []byte, err error) {
	err = v.db.QueryRowContext(ctx, "SELECT bytes FROM artifact_blob WHERE digest = ?", digest).Scan(&b)
	return b, err
}

// Events returns the bytes of the Ledger events above sequence after, in order, at most limit.
// A limit below 1 gives none.
func (v *View) Events(ctx context.Context, after int64, limit int) (out [][]byte, err error) {
	return v.records(ctx, `SELECT c.bytes FROM ledger_event e JOIN record_revision r ON r.record_id = e.id
		JOIN record_content c ON c.digest = r.content WHERE e.application_sequence > ? ORDER BY e.application_sequence, e.event_index LIMIT ?`, after, max(limit, 0))
}

func (v *View) records(ctx context.Context, query string, args ...any) (out [][]byte, err error) {
	return list(ctx, v, func(b *[]byte) []any { return []any{b} }, query, args...)
}

// list reads each row of a query's answer into the places that in gives for it.
func list[T any](ctx context.Context, v *View, in func(*T) []any, query string, args ...any) (out []T, err error) {
	rows, err := v.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var t T
		if err := rows.Scan(in(&t)...); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// ErrNoGrants says that no storage grant was ever published, so nobody knows what is stored.
var ErrNoGrants = errors.New("no storage grant is published")

// Storage is what counts against the storage limit, in bytes: stored is the most that retired grants can have stored, and
// open is every other grant in full. An inventory counts in place of every grant that was retired before it.
func (v *View) Storage(ctx context.Context) (stored, open int64, err error) {
	var grants int
	err = v.db.QueryRowContext(ctx, `WITH g AS (SELECT s.*, r.application_sequence AS at FROM storage_grant s
			JOIN record_revision r ON r.record_id = s.id AND r.revision = s.revision),
		i AS (SELECT coalesce(max(at), 0) AS at FROM g WHERE retired_by = 'INVENTORY')
		SELECT count(*), coalesce(sum(bytes) FILTER (WHERE retired_by IS NULL), 0),
			coalesce(sum(retired_bytes) FILTER (WHERE retired_by = 'FINAL_SUM' AND g.at >= i.at), 0)
			+ coalesce(max(retired_bytes) FILTER (WHERE retired_by = 'INVENTORY' AND g.at = i.at), 0) FROM g, i`).Scan(&grants, &open, &stored)
	if err == nil && grants == 0 {
		err = ErrNoGrants
	}
	return stored, open, err
}

// Obligations returns the bytes of every provider obligation whose outcome is not proved, by its ID.
func (v *View) Obligations(ctx context.Context) ([][]byte, error) {
	return v.records(ctx, `SELECT c.bytes FROM provider_obligation o JOIN record_revision r ON r.record_id = o.id AND r.revision = o.revision
		JOIN record_content c ON c.digest = r.content WHERE o.step NOT IN ('SUCCEEDED', 'FAILED') ORDER BY o.id`)
}

// OpenGrants returns the bytes of every storage grant that is not retired, by its ID.
func (v *View) OpenGrants(ctx context.Context) (out [][]byte, err error) {
	return v.records(ctx, `SELECT c.bytes FROM storage_grant s JOIN record_revision r ON r.record_id = s.id AND r.revision = s.revision
		JOIN record_content c ON c.digest = r.content WHERE s.retired_by IS NULL ORDER BY s.id`)
}

// List returns the bytes of a kind's current records, the last one first saved at the front: in one state unless state is "", after the
// record after unless that is "", and at most limit. The kind is a table's name with a state, and never a caller's own text.
func (v *View) List(ctx context.Context, kind, state, after string, limit int) (out [][]byte, err error) {
	return v.records(ctx, `WITH l AS (SELECT id, revision, state, (SELECT min(application_sequence) FROM record_revision WHERE record_id = id) AS at FROM `+kind+`)
		SELECT c.bytes FROM l JOIN record_revision r ON r.record_id = l.id AND r.revision = l.revision JOIN record_content c ON c.digest = r.content
		WHERE ?1 IN ('', l.state) AND (?2 = '' OR (l.at, l.id) < (SELECT min(application_sequence), ?2 FROM record_revision WHERE record_id = ?2))
		ORDER BY l.at DESC, l.id DESC LIMIT ?3`, state, after, max(limit, 0))
}

// GrantPrefixes returns every prefix that a storage grant was ever for.
func (v *View) GrantPrefixes(ctx context.Context) (out []string, err error) {
	b, err := v.records(ctx, `SELECT DISTINCT p.value FROM storage_grant s JOIN record_revision r ON r.record_id = s.id AND r.revision = s.revision
		JOIN record_content c ON c.digest = r.content, json_each(c.bytes, '$.prefixes') p ORDER BY 1`)
	for _, p := range b {
		out = append(out, string(p))
	}
	return out, err
}

// LastAudit is the audit that was stored last, or nil. A clock that was put back doesn't matter.
func (v *View) LastAudit(ctx context.Context) (*Audit, error) {
	var a Audit
	var at string
	var held sql.NullString
	err := v.db.QueryRowContext(ctx, "SELECT position, image_digest, finished_at, held_since FROM publication_audit ORDER BY application_sequence DESC LIMIT 1").Scan(&a.Position, &a.Image, &at, &held)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	} else if err == nil {
		a.At, err = time.Parse(auditTime, at)
	}
	if err == nil && held.Valid {
		a.Held, err = time.Parse(auditTime, held.String)
	}
	return &a, err
}

// Link is a record that has to do with another one: how, how many there are of that sort, and its bytes.
type Link struct {
	Of, Relation string
	Total        int
	Record       []byte
}

// Links returns what has to do with these records, by record and relation, the last saved first and at most limit of
// each sort. A cleared blocker and a resolved Finding are none, and each earlier revision of a record is one. A Finding is
// a blocker of what it says that it blocks, and of a target whose current revision names it, resolved or not.
func (v *View) Links(ctx context.Context, relations, ids []string, limit int) ([]Link, error) {
	sorts, _ := json.Marshal(relations)
	of, _ := json.Marshal(ids)
	return list(ctx, v, func(l *Link) []any { return []any{&l.Of, &l.Relation, &l.Total, &l.Record} }, `WITH q AS (SELECT value FROM json_each(?1)), l (of, relation, id, revision) AS (
			SELECT work_item_id, 'blocker', id, revision FROM work_item_blocker WHERE state = 'ACTIVE' AND work_item_id IN q
			UNION SELECT b.value ->> 'id', 'blocker', f.id, f.revision FROM finding f JOIN record_revision r ON r.record_id = f.id AND r.revision = f.revision
				JOIN record_content c ON c.digest = r.content JOIN json_each(CAST(c.bytes AS TEXT), '$.blocks') b WHERE f.treatment <> 'RESOLVED' AND b.value ->> 'id' IN q
			UNION SELECT t.id, 'blocker', f.id, f.revision FROM validation_target t JOIN record_revision r ON r.record_id = t.id AND r.revision = t.revision
				JOIN record_content c ON c.digest = r.content JOIN json_each(CAST(c.bytes AS TEXT), '$.blockers') b JOIN finding f ON f.id = b.value ->> 'id' WHERE t.id IN q
			UNION SELECT d.work_item_id, 'prerequisite', p.record_id, max(p.revision) FROM work_item_dependency d
				JOIN record_revision p ON p.record_id = d.prerequisite_id WHERE d.work_item_id IN q GROUP BY d.work_item_id, p.record_id
			UNION SELECT coalesce(work_item_id, subject_id), 'attempt', id, revision FROM worker_attempt WHERE coalesce(work_item_id, subject_id) IN q
			UNION SELECT subject_id, 'finding', id, revision FROM finding WHERE treatment <> 'RESOLVED' AND subject_id IN q
			UNION SELECT work_item_id, 'finding', id, revision FROM finding WHERE treatment <> 'RESOLVED' AND work_item_id IN q
			UNION SELECT b.value ->> 'id', 'finding', f.id, f.revision FROM finding f JOIN record_revision r ON r.record_id = f.id AND r.revision = f.revision
				JOIN record_content c ON c.digest = r.content JOIN json_each(CAST(c.bytes AS TEXT), '$.validation_targets') b WHERE f.treatment <> 'RESOLVED' AND b.value ->> 'id' IN q
			UNION SELECT work_item_id, 'evidence', id, revision FROM verification_evidence WHERE work_item_id IN q
			UNION SELECT worker_attempt_id, 'evidence', id, revision FROM verification_evidence WHERE worker_attempt_id IN q
			UNION SELECT r.record_id, 'earlier', r.record_id, r.revision FROM record_revision r WHERE r.record_id IN q
				AND r.revision < (SELECT max(revision) FROM record_revision WHERE record_id = r.record_id)),
		n AS (SELECT l.of, l.relation, r.content, count(*) OVER (PARTITION BY l.of, l.relation) AS total,
			row_number() OVER (PARTITION BY l.of, l.relation ORDER BY r.application_sequence DESC, l.id) AS place
			FROM l JOIN record_revision r ON r.record_id = l.id AND r.revision = l.revision WHERE l.relation IN (SELECT value FROM json_each(?2)))
		SELECT n.of, n.relation, n.total, c.bytes FROM n JOIN record_content c ON c.digest = n.content
		WHERE n.place <= ?3 ORDER BY n.of, n.relation, n.place`, string(of), string(sorts), limit)
}

// Release is the owner's execution release that covers a Work Item.
type Release struct {
	Ref      Ref
	Covers   int64 // the Work Item's revision that the released package holds
	Sequence int64 // of the transaction that saved the release
	Place    int64 // the Work Item's place among what the package proposes
}

// ReleaseOf returns the last execution release that the owner confirmed here up to the sequence at, that no other one had
// replaced by then, and whose package proposes the Work Item: its own file names it as an input. That its bundle holds the
// item isn't enough. It has no ID if there is none.
func (v *View) ReleaseOf(ctx context.Context, item string, at int64) (r Release, err error) {
	r.Ref = Ref{Kind: "phase_release", Revision: 1}
	err = v.db.QueryRowContext(ctx, `WITH released AS (SELECT p.id, r.application_sequence AS at, CAST(k.bytes AS TEXT) AS package FROM phase_release p
			JOIN record_revision r ON r.record_id = p.id JOIN record_content c ON c.digest = r.content
			JOIN record_revision q ON q.record_id = json_extract(CAST(c.bytes AS TEXT), '$.package.id') AND q.revision = json_extract(CAST(c.bytes AS TEXT), '$.package.revision')
			JOIN record_content k ON k.digest = q.content
			WHERE p.owner_action_id IS NOT NULL AND json_extract(CAST(c.bytes AS TEXT), '$.phase') = 'EXECUTION' AND r.application_sequence <= ?2
				AND NOT EXISTS (SELECT 1 FROM phase_release n JOIN record_revision s ON s.record_id = n.id WHERE n.replaces_id = p.id AND s.application_sequence <= ?2))
		SELECT released.id, json_extract(f.value, '$.record.revision'), at, i.key FROM released JOIN json_each(package, '$.files') f JOIN json_each(package, '$.files') own
			JOIN artifact_blob b ON b.digest = json_extract(own.value, '$.artifact.digest') JOIN json_each(CAST(b.bytes AS TEXT), '$.inputs') i
		WHERE json_extract(f.value, '$.record.id') = ?1 AND json_extract(own.value, '$.source.id') = json_extract(package, '$.source.id')
			AND json_extract(i.value, '$.id') = ?1 ORDER BY at DESC LIMIT 1`, item, at).
		Scan(&r.Ref.ID, &r.Covers, &r.Sequence, &r.Place)
	if errors.Is(err, sql.ErrNoRows) {
		return Release{}, nil
	}
	return r, err
}

// Proposal is a Work Item that a Review Package proposes.
type Proposal struct{ Package, Item string }

// Proposed returns the Work Items that the packages of an Initiative propose, in the order in which the packages came first. Of one
// import, a package that a plan there was based on comes before the others. What a later revision says changes no order.
func (v *View) Proposed(ctx context.Context, initiative string) (out []Proposal, err error) {
	rows, err := v.db.QueryContext(ctx, `SELECT p.id, i.value ->> 'id' FROM review_package p JOIN record_revision r ON r.record_id = p.id AND r.revision = p.revision
			JOIN record_revision f ON f.record_id = p.id AND f.revision = 1 JOIN record_content c ON c.digest = r.content
			JOIN record_content g ON g.digest = f.content JOIN artifact_blob h ON h.digest = CAST(g.bytes AS TEXT) ->> '$.manifest.digest'
			JOIN artifact_blob m ON m.digest = CAST(c.bytes AS TEXT) ->> '$.manifest.digest' JOIN json_each(CAST(c.bytes AS TEXT), '$.files') own
			JOIN artifact_blob b ON b.digest = own.value ->> '$.artifact.digest' JOIN json_each(CAST(b.bytes AS TEXT), '$.inputs') i
		WHERE CAST(m.bytes AS TEXT) ->> '$.scope.initiative' = ? AND own.value ->> '$.source.id' = CAST(c.bytes AS TEXT) ->> '$.source.id'
			AND i.value ->> 'id' IN (SELECT id FROM work_item) ORDER BY f.application_sequence, NOT EXISTS (
			SELECT 1 FROM json_each(CAST(h.bytes AS TEXT), '$.artifacts') n JOIN artifact_blob s ON s.digest = n.value ->> '$.sha256'
			WHERE CAST(s.bytes AS TEXT) ->> '$.source_package.id' = CAST(c.bytes AS TEXT) ->> '$.source.id'), p.id, i.key`, initiative)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var one Proposal
		err = errors.Join(err, rows.Scan(&one.Package, &one.Item))
		out = append(out, one)
	}
	return out, errors.Join(err, rows.Err())
}

// Owned returns the current records of a kind that belong to a project, or to a Work Item, in the order of their IDs.
func (v *View) Owned(ctx context.Context, kind, by string) ([][]byte, error) {
	column := map[string]string{"work_item": "project_id", "validation_target": "project_id", "worker_attempt": "work_item_id",
		"work_item_blocker": "work_item_id", "work_item_dependency": "work_item_id", "verification_plan": "work_item_id"}[kind]
	if column == "" {
		return nil, fmt.Errorf("nothing lists each %q of a record", kind)
	}
	return v.records(ctx, "SELECT c.bytes FROM "+kind+" o JOIN record_revision r ON r.record_id = o.id AND r.revision = o.revision JOIN record_content c ON c.digest = r.content WHERE o."+column+" = ? ORDER BY o.id", by)
}

// Root is a published position from which the database can be built again.
type Root struct {
	Position uint64
	Sequence int64
	Image    string
}

// Roots lists a lineage's recovery roots, the newest first.
func (v *View) Roots(ctx context.Context, lineage string) ([]Root, error) {
	return list(ctx, v, func(r *Root) []any { return []any{&r.Position, &r.Sequence, &r.Image} },
		"SELECT position, application_sequence, image_digest FROM recovery_root WHERE lineage = ? ORDER BY position DESC", lineage)
}

// ErrFar says that a rebuild after damage to the snapshot in use no longer fits what is set aside for it.
var ErrFar = errors.New("a rebuild from before the snapshot in use takes many requests")

// The requests of one publication ticket, and of the control grant (P12b).
const ticketRequests, controlRequests = 8192, 24576

// WayBack is how many files a rebuild of the published position would read one by one.
type WayBack struct {
	Newest int // from the newest recovery root
	Older  int // from the newest root before the snapshot in use: if that snapshot is damaged
	Empty  int // from the first file
}

// WayBack counts for the published position at. snapshot is where the snapshot is that a stock restore starts from.
func (v *View) WayBack(ctx context.Context, lineage string, at, snapshot uint64) (WayBack, error) {
	w := WayBack{int(at), int(at), int(at)}
	roots, err := v.Roots(ctx, lineage)
	for _, r := range roots {
		if r.Position > at { // only files before at are read
			continue
		}
		n := int(at - r.Position)
		w.Newest = min(w.Newest, n)
		if r.Position < snapshot {
			w.Older = min(w.Older, n)
		}
	}
	return w, err
}

// Warn is nil, or ErrFar once the way from before the snapshot passes one ticket. It says so again once that passes the
// control grant, because then the owner has to allow more before a recovery can end.
func (w WayBack) Warn() error {
	switch {
	case w.Older > controlRequests:
		return fmt.Errorf("%w: %d, and the control grant has %d", ErrFar, w.Older, controlRequests)
	case w.Older > ticketRequests:
		return fmt.Errorf("%w: %d, and one ticket has %d", ErrFar, w.Older, ticketRequests)
	}
	return nil
}

// Commit is a Git commit that a record names, and its repository's record.
type Commit struct{ Repository, Name string }

// Commits lists the commits that any revision up to a sequence names, a base too. A tree is part of its commit. A record that
// names no repository means the one of its Work Item.
func (v *View) Commits(ctx context.Context, through int64) ([]Commit, error) {
	return list(ctx, v, func(c *Commit) []any { return []any{&c.Repository, &c.Name} }, `SELECT DISTINCT
		coalesce(json_extract(CAST(c.bytes AS TEXT), t.path || '.repository.id'), json_extract(CAST(c.bytes AS TEXT), '$.repository.id'),
			(SELECT json_extract(CAST(i.bytes AS TEXT), '$.repository.id') FROM record_revision w JOIN record_content i ON i.digest = w.content
				WHERE w.record_id = json_extract(CAST(c.bytes AS TEXT), '$.work_item.id') AND w.revision = json_extract(CAST(c.bytes AS TEXT), '$.work_item.revision'))), t.atom
		FROM record_revision r JOIN record_content c ON c.digest = r.content, json_tree(CAST(c.bytes AS TEXT)) t
		WHERE r.application_sequence <= ? AND t.key IN ('commit', 'base') AND t.type = 'text' ORDER BY 1, 2`, through)
}

// Artifacts lists everything in the external storage that the commands up to the sequence through need.
func (v *View) Artifacts(ctx context.Context, through int64) ([]Artifact, error) {
	return list(ctx, v, func(a *Artifact) []any { return []any{&a.Digest, &a.Location, &a.Size} },
		"SELECT digest, location, size FROM artifact WHERE application_sequence <= ? ORDER BY location", through)
}

// Published says which lineage and sequence were published at a position with this image. found is false if no receipt says so.
func (v *View) Published(ctx context.Context, position uint64, image string) (lineage string, sequence int64, found bool, err error) {
	err = v.db.QueryRowContext(ctx, `SELECT json_extract(body, '$.lineage'), published_sequence FROM publication_receipt
		WHERE json_extract(body, '$.txid') = printf('%016x', ?) AND json_extract(body, '$.image_sha256') = ?
		ORDER BY application_sequence DESC LIMIT 1`, position, image).Scan(&lineage, &sequence)
	if errors.Is(err, sql.ErrNoRows) {
		return "", 0, false, nil
	}
	return lineage, sequence, err == nil, err
}
