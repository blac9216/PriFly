package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// The two stock restores of a published position (ADR-0033): the reseed that verify makes after a doubt, and the
// audit. Each has a file of its own in DIR, and both require the digest that the coordination record holds.

// errMismatch is a restored position that is not the image which was published there.
var errMismatch = errors.New("audit mismatch: a restored published position has another digest")

// published reads the coordination record, which must be of this run and publish p with its digest. If later is set,
// the record may have moved on to a later sequence, and then says nothing about p.
func (st *runState) published(p *position, later bool) error {
	o, err := st.objects()
	if err != nil {
		return err
	}
	body, _, err := o.get(coordinationKey)
	if err != nil {
		return err
	}
	c, err := decodeCoordination(body)
	switch {
	case err != nil || c.Replica.Lineage != st.Lineage || c.Factory.ID != st.Factory || c.Receipt == nil:
		return fmt.Errorf("coordination record %s (%v) has no receipt of this run", body, err)
	case later && c.Sequence > st.FixtureSeq+p.Seq:
		return nil
	case c.Sequence != st.FixtureSeq+p.Seq || c.Position.TXID != fmt.Sprintf("%016x", p.TXID):
		return fmt.Errorf("the record publishes sequence %d at %s, not %d at %016x", c.Sequence-st.FixtureSeq, c.Position.TXID, p.Seq, p.TXID)
	case c.Receipt.Image != p.SHA256:
		return fmt.Errorf("the record's digest of sequence %d differs: %s, not %s", p.Seq, c.Receipt.Image, p.SHA256)
	}
	return nil
}

// restorePublished restores published position p with the stock tool to path, and returns the file's digest. One that
// is not p's is errMismatch. Any other error gives the tool's own words and says only that the restore failed: the
// probe can't tell lasting damage from a passing fault. The caller removes the file.
func restorePublished(st *runState, p *position, path string) (string, error) {
	_ = os.Remove(path) // a step that was killed may have left one, and the tool writes over none
	want := fmt.Sprintf("%016x", p.TXID)
	if _, err := stockRestore(st, want, path); err != nil {
		return "", fmt.Errorf("the restore of published position %s failed: %w", want, err)
	}
	sum, err := fileSHA256(path)
	if err == nil && sum != p.SHA256 {
		err = fmt.Errorf("%w: sequence %d at %s was published as %s and restores as %s", errMismatch, p.Seq, want, p.SHA256, sum)
	}
	return sum, err
}

// reseed makes the verifier image a stock restore of the published position, never of a later one: nothing recorded
// vouches for a position that is not published. The record and the saved state must agree on it.
func reseed(st *runState) (*image, error) {
	p := st.Published
	if err := st.published(p, false); err != nil {
		return nil, err
	}
	path := filepath.Join(st.Dir, "reseed.db")
	defer os.Remove(path)
	sum, err := restorePublished(st, p, path)
	if err != nil {
		return nil, err
	}
	return &image{st.imagePath(), p.TXID, sum}, os.Rename(path, st.imagePath())
}

// auditStep RUN SEQ TXID SHA256: restore the published position that the runner names and require its digest, beside
// whatever the lane does. It leaves the verifier image and the saved state alone.
func auditStep(st *runState, a []string) (map[string]any, error) {
	seq, txid, err := frontier(a)
	if err != nil {
		return nil, err
	}
	p := &position{seq, txid, a[2]}
	if err := st.published(p, true); err != nil {
		return nil, err
	}
	path := filepath.Join(st.Dir, "audit.db")
	defer os.Remove(path)
	sum, err := restorePublished(st, p, path)
	return map[string]any{"auditSeq": seq, "auditTxid": a[1], "expectedImage": a[2], "restoredImage": sum}, err
}
