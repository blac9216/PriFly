package main

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
)

// The group path (ADR-0033): group commits 1 to maxGroup commands one by one, sync replicates them once, verify
// advances the verifier image to their position once, and publish makes the one conditional update, which carries
// the verification receipt. Until publish has succeeded the lane is blocked: group refuses another group.

const maxGroup = 16

// predecessors records what the group path assumes about earlier commands, for each P13 kind, so that the product
// can be compared with it (ADR-0033; persistence-and-durability.md, "Group publication"). Published says whether the
// record that a command moves must be published at its current revision. If not, an earlier member of the same group
// may have written that revision, and it counts for ordering, revisions and conflicts only. Limits:
//   - No kind here reads a gate, permit, certificate or owner release. The product must have those published.
//   - The probe never has more than two unfinished Worker Attempts.
//   - A pending termination frees its slot at once, so in the burst one group may admit an attempt on a slot that the
//     same group freed. If PriFly waits for that termination to be published, the product may group less.
var predecessors = map[string]struct {
	Published bool
	Rule      string
}{
	"package-revision":      {false, "revises its annotation's current revision, which may be pending"},
	"attempt-result":        {true, "advances only a published attempt state; the count of unfinished attempts includes pending ones"},
	"finding-review":        {false, "holds the first untriaged Finding, passing over any that a pending member has held"},
	"target-reconciliation": {false, "revises the first validated target, passing over any that a pending member has revised"},
}

// group RUN FIRST N[,N...]: commit commands N in that order (0, alone: a renewal), each in its own transaction,
// from the runner's sequence FIRST. A command that does not commit takes no sequence and is no member: its
// entry says why, and the rest still commit. If none commits, the step fails. An unclear commit stops the run.
func group(st *runState, a []string) (map[string]any, error) {
	ns, err := counts(append([]string{a[0]}, strings.Split(a[1], ",")...))
	if err != nil {
		return nil, err
	}
	seq, ns := ns[0], ns[1:]
	sorted := slices.Sorted(slices.Values(ns))
	switch {
	case len(ns) > maxGroup || len(slices.Compact(sorted)) != len(ns) || len(ns) > 1 && sorted[0] == 0:
		return nil, fmt.Errorf("commands %v are not 1 to %d different ones, or a renewal alone", ns, maxGroup)
	case st.Published == nil || seq != st.Published.Seq+1 || len(st.Members) > 0:
		return nil, fmt.Errorf("sequence %d does not follow the published %+v, or %d members are unresolved", seq, st.Published, len(st.Members))
	}
	var commands []any
	for _, n := range ns {
		out, m, err := apply(st, seq, n, st.FixtureSeq+st.Published.Seq)
		if errors.Is(err, errUnclear) {
			return nil, st.stop(err)
		} else if err != nil {
			commands = append(commands, map[string]any{"n": n, "error": err.Error()})
			continue
		}
		st.Members = append(st.Members, *m)
		if err = st.save(); n > 0 { // a committed command's artifact is spent
			err = errors.Join(err, os.Remove(st.staged(n)))
		}
		if err != nil {
			return nil, err
		}
		out["n"], out["seq"] = n, seq
		commands, seq = append(commands, out), seq+1
	}
	if len(st.Members) == 0 {
		return nil, fmt.Errorf("no command committed: %v", commands)
	}
	return map[string]any{"commands": commands}, nil
}

// verify RUN SEQ TXID: advance the image from the published position to TXID and check it there, for a group that
// ends at SEQ (image.verify). After any doubt it reseeds the image and applies the new files once more; if that fails
// too, the group stays unresolved and verify may be called again. A file that holds every page, or a reseed with
// another digest, stops the run. It reports each member's artifact digest as the image holds it, and why it reseeded.
func verify(st *runState, a []string) (map[string]any, error) {
	seq, txid, err := frontier(a)
	if err != nil {
		return nil, err
	}
	if len(st.Members) == 0 || st.Proven != nil || seq != st.Published.Seq+int64(len(st.Members)) {
		return nil, fmt.Errorf("sequence %d does not end a group that waits for verification", seq)
	}
	o, err := st.objects()
	if err != nil {
		return nil, err
	}
	im, first := &image{st.imagePath(), st.Published.TXID, st.Published.SHA256}, st.Published.Seq+1
	results := make([]string, len(st.Members))
	for i, m := range st.Members {
		results[i] = m.Result
	}
	doubt := ""
	if err = im.verify(o, st, txid, first, results); err != nil && !errors.Is(err, errWholeDatabase) {
		doubt = err.Error()
		if im, err = reseed(st); err == nil {
			err = im.verify(o, st, txid, first, results)
		}
		if err != nil {
			err = fmt.Errorf("%w (reseeding because: %s)", err, doubt)
		}
	}
	if errors.Is(err, errWholeDatabase) || errors.Is(err, errMismatch) {
		return nil, st.stop(err)
	} else if err != nil {
		return nil, err
	}
	db, err := openImage(im.path)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	payloads := make([]string, len(results))
	for i := range payloads {
		if payloads[i], err = payloadAt(db, st.FixtureSeq+first+int64(i)); err != nil {
			return nil, err
		}
	}
	st.Proven = &position{seq, im.at, im.sha256}
	return map[string]any{"restoreTxid": a[1], "restoredSeq": seq, "integrity": "ok", "verification": "INCREMENTAL", "image": im.sha256,
		"reseeded": doubt, "payloads": payloads}, st.save()
}

// publish RUN SEQ TXID: the group's one conditional update, from the published sequence to SEQ, with the receipt
// of the position verify proved. The record it replaces must carry the receipt of the published image, and the
// read-back must be the bytes it wrote.
func publish(st *runState, a []string) (map[string]any, error) {
	seq, txid, err := frontier(a)
	if err != nil {
		return nil, err
	}
	if st.Proven == nil || st.Proven.Seq != seq || st.Proven.TXID != txid {
		return nil, fmt.Errorf("sequence %d at %s is not the verified %+v", seq, a[1], st.Proven)
	}
	r, err := receipt(st, st.Proven, st.Members)
	if err != nil {
		return nil, err
	}
	got, err := update(st, st.Published.Seq, seq, a[1], r)
	if err != nil {
		return nil, err
	}
	st.Published, st.Proven, st.Members = st.Proven, nil, nil
	return map[string]any{"casSeq": got.Sequence - st.FixtureSeq, "casTxid": got.Position.TXID, "casImage": got.Receipt.Image}, st.save()
}

// stop records why no later step of the run may start (loadState refuses them), and returns err.
func (st *runState) stop(err error) error {
	st.Stopped = err.Error()
	return errors.Join(err, st.save())
}
