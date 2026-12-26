package main

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// groupSetup is a run whose record and image are at sequence 4, with a group of two proved at sequence 6.
func groupSetup(t *testing.T) (*runState, *fakeStore) {
	st, f := casSetup(t, 4)
	_ = os.WriteFile(filepath.Join(st.Dir, "litestream.yml"), []byte("x"), 0o600)
	m := func(s string) member { return member{"cmd_" + strings.Repeat(s, 32), strings.Repeat(s, 64)} }
	st.Published, st.Proven = &position{4, 1, strings.Repeat("a", 64)}, &position{6, 0xaa, strings.Repeat("b", 64)}
	st.Members = []member{m("1"), m("2")}
	f.body = coordinationAt(t, st, 4, "0000000000000001", func(r map[string]any) { r["receipt"], _ = receipt(st, st.Published, nil) })
	return st, f
}

func TestPublishMovesTheRecordOnceWithTheReceipt(t *testing.T) {
	args := []string{"6", "00000000000000aa"}
	st, f := groupSetup(t)
	out, err := publish(st, args)
	if err != nil || out["casSeq"] != int64(6) || out["casTxid"] != args[1] || out["casImage"] != strings.Repeat("b", 64) || len(f.ifMatch) != 1 || f.ifMatch[0] != `"v0"` {
		t.Fatalf("publish: %v %v, If-Match %q", out, err, f.ifMatch)
	}
	before, _ := groupSetup(t) // receipt_test.go has the receipt's bytes
	if want := coordinationAt(t, st, 6, args[1], func(r map[string]any) { r["receipt"], _ = receipt(before, before.Proven, before.Members) }); string(f.body) != string(want) {
		t.Fatalf("wrote %s, want %s", f.body, want)
	}
	if saved, err := loadState(st.Dir); err != nil || *saved.Published != (position{6, 0xaa, strings.Repeat("b", 64)}) || saved.Proven != nil || saved.Members != nil {
		t.Fatalf("saved %+v %v", saved, err)
	}
	for name, c := range map[string]struct {
		change func(*runState, *fakeStore)
		puts   int
	}{
		"an unverified group":      {func(st *runState, _ *fakeStore) { st.Proven = nil }, 0},
		"another sequence":         {func(st *runState, _ *fakeStore) { st.Proven.Seq = 7 }, 0},
		"another position":         {func(st *runState, _ *fakeStore) { st.Proven.TXID = 0xab }, 0},
		"no members":               {func(st *runState, _ *fakeStore) { st.Members = nil; st.Published.Seq = 6 }, 0},
		"no receipt in the record": {func(st *runState, f *fakeStore) { f.body = coordinationAt(t, st, 4, "0000000000000001", nil) }, 0},
		"another image's receipt":  {func(st *runState, _ *fakeStore) { st.Published.SHA256 = strings.Repeat("c", 64) }, 0},
		"a lost race":              {func(_ *runState, f *fakeStore) { f.afterGet = func(f *fakeStore) { f.version++ } }, 1},
		"a read-back that has no receipt": {func(st *runState, f *fakeStore) {
			f.afterPut = func(f *fakeStore) { f.body = coordinationAt(t, st, 6, args[1], nil) }
		}, 1},
	} {
		st, f := groupSetup(t)
		proven := *st.Proven
		c.change(st, f)
		out, err := publish(st, args)
		if unverified := st.Proven == nil || *st.Proven != proven; err == nil || len(f.ifMatch) != c.puts || unverified != strings.Contains(err.Error(), "is not the verified") {
			t.Errorf("%s: %v %v, %d PUTs, want a refusal after %d", name, out, err, len(f.ifMatch), c.puts)
		}
	}
}

// verify proves exactly the group's members, once. A member that the image does not hold is never acknowledged.
func TestVerifyProvesOnlyTheMembersTheImageHolds(t *testing.T) {
	c := newChain(t)
	const at, to = 3, 7
	files := map[string][]byte{}
	for k, b := range c.files {
		files["b/p/"+k] = b
	}
	_, fixtureSeq, _, _ := localState(filepath.Join(c.dir, "q13.db"))
	setup := func() *runState {
		st, _ := groupSetup(t)
		im := c.seeded(t, at, c.db[at-1])
		if err := os.Rename(im.path, st.imagePath()); err != nil {
			t.Fatal(err)
		}
		u, _ := url.Parse(serveFiles(t, files).base)
		_ = os.WriteFile(filepath.Join(st.Dir, "port"), []byte(u.Port()), 0o600)
		st.FixtureSeq, st.Published, st.Proven, st.Members = fixtureSeq, &position{c.seq[at-1], at, im.sha256}, nil, nil
		for _, r := range c.results[c.seq[at-1]:c.seq[to-1]] {
			st.Members = append(st.Members, member{Result: r})
		}
		return st
	}
	st, last := setup(), c.seq[to-1]
	args := []string{fmt.Sprint(last), "0000000000000007"}
	out, err := verify(st, args)
	if err != nil || out["restoredSeq"] != last || out["image"] != fmt.Sprintf("%x", sha256.Sum256(c.db[to-1])) || len(out["payloads"].([]string)) != len(st.Members) {
		t.Fatalf("verify: %v %v", out, err)
	}
	if _, err := verify(st, args); err == nil || !strings.Contains(err.Error(), "waits for verification") {
		t.Errorf("a second verification: %v", err)
	}
	st = setup()
	if _, err := verify(st, []string{fmt.Sprint(last - 1), args[1]}); err == nil || st.Proven != nil {
		t.Errorf("a sequence that is not the group's last: %v", err)
	}
	st = setup()
	st.Members = append(st.Members, member{Result: strings.Repeat("0", 64)})
	if _, err := verify(st, []string{fmt.Sprint(last + 1), args[1]}); err == nil || !strings.Contains(err.Error(), "ends at sequence") || st.Proven != nil {
		t.Errorf("a member the image does not hold: %v, proven %v", err, st.Proven)
	}
}

// miniRun is a run at its fixture, on a small database.
func miniRun(t *testing.T) *runState {
	st, _ := objSetup(t)
	miniDB(t, st.Dir)
	_, st.FixtureSeq, _, _ = localState(filepath.Join(st.Dir, "q13.db"))
	st.Published = &position{}
	return st
}

// An unclear commit fails the whole step, and every later step of the run, whether or not the command is applied.
func TestGroupStopsTheRunAtAnUnclearCommit(t *testing.T) {
	defer func() { commitTx = (*sql.Tx).Commit }()
	for _, settle := range []func(*sql.Tx) error{(*sql.Tx).Commit, (*sql.Tx).Rollback} {
		st := miniRun(t)
		commitTx = func(tx *sql.Tx) error { return errors.Join(errors.New("I/O"), settle(tx)) }
		out, err := group(st, []string{"1", "0"})
		commitTx = (*sql.Tx).Commit
		if !errors.Is(err, errUnclear) || out != nil {
			t.Errorf("an unclear commit: %v %v", out, err)
		}
		if st, err := loadState(st.Dir); err == nil || !strings.Contains(err.Error(), errUnclear.Error()) { // every step loads it first
			t.Errorf("the run goes on after an unclear commit: %+v %v", st, err)
		}
	}
}

func TestGroupRefusesWhatIsNotOneGroup(t *testing.T) {
	st := miniRun(t)
	for _, c := range [][3]string{{"1", "1,1", "different"}, {"1", "0,1", "alone"}, {"1", "1,2,3,4,5,6,7,8,9,10,11,12,13,14,15,16,17", "1 to 16"}, {"1", "", "not a count"},
		{"2", "0", "does not follow"}, {"1", "5,6", "no command committed"}} {
		if out, err := group(st, c[:2]); err == nil || !strings.Contains(err.Error(), c[2]) || len(st.Members) != 0 {
			t.Errorf("group %v: %v %v, want a refusal naming %q", c[:2], out, err, c[2])
		}
	}
	if _, err := group(st, []string{"1", "0"}); err != nil || len(st.Members) != 1 {
		t.Fatalf("a renewal alone: %v, %d members", err, len(st.Members))
	}
	st.Published = &position{Seq: 1}
	if _, err := group(st, []string{"2", "0"}); err == nil || !strings.Contains(err.Error(), "unresolved") {
		t.Errorf("a group behind an unresolved one: %v", err)
	}
}
