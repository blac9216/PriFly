package main

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// The published position of these runs, and the one that their group waits at. No other may be restored.
const doubtAt, doubtTo, publishedTXID, waitingTXID = 3, 7, "0000000000000003", "0000000000000007"

func (c *chain) digest(at int) string { return fmt.Sprintf("%x", sha256.Sum256(c.db[at-1])) }

// recordOf is the coordination record that publishes p, with a receipt unless p has no digest.
func recordOf(t *testing.T, st *runState, p position) []byte {
	return coordinationAt(t, st, p.Seq, fmt.Sprintf("%016x", p.TXID), func(r map[string]any) {
		if p.SHA256 != "" {
			r["receipt"], _ = receipt(st, &p, nil)
		}
	})
}

// doubted is a run whose group waits, with its record in files. Its Litestream is a stand-in that restores what stock
// holds under a position, once as many restores as together have started, each to a file of its own. restored lists the
// positions asked for.
func (c *chain) doubted(t *testing.T, files, once map[string][]byte, together int) (st *runState, stock string, restored func() string) {
	t.Helper()
	st, stock = c.waiting(t, files, once, doubtAt, doubtTo), t.TempDir()
	st.Litestream = filepath.Join(stock, "litestream")
	script := fmt.Sprintf(`#!/bin/sh
cd %s; while [ $# -gt 1 ]; do case $1 in -txid) t=$2;; -o) o=$2;; esac; shift; done
n=${o##*/}; [ ! -e "$o" ] && mkdir "$n" || exit 8; echo $t >>log; i=0; while [ $(wc -l <log) -lt %d ]; do i=$((i + 1)); [ $i -lt 500 ] || exit 9; sleep 0.01; done
rmdir "$n"; cp $t "$o" && printf '{"txid":"%%s"}' $t
`, stock, together)
	err := os.WriteFile(st.Litestream, []byte(script), 0o700)
	for i, b := range c.db {
		err = errors.Join(err, os.WriteFile(filepath.Join(stock, fmt.Sprintf("%016x", i+1)), b, 0o600))
	}
	if err != nil {
		t.Fatal(err)
	}
	files["b/p/"+coordinationKey] = recordOf(t, st, *st.Published)
	return st, stock, func() string { b, _ := os.ReadFile(filepath.Join(stock, "log")); return string(b) }
}

// V03e, V03c and V03g after a reseed: any doubt restores the published position, and then applies the new files again.
// A fault that has passed lets the group complete. One that stays leaves it unresolved, until the file is mended. A file
// that holds every page is no reason to reseed, and stops the run whether it is met before a reseed or after.
func TestVerifyReseedsAfterAnyDoubt(t *testing.T) { reseeds(t, newChain(t)) }

func reseeds(t *testing.T, c *chain) {
	k, before := "b/p/"+level0Key(doubtTo), "b/p/"+level0Key(doubtTo-1)
	sound, seed := c.stored(), c.db[doubtAt-1]
	last, n := sound[k], len(sound[k])
	flip := func(b []byte, i int) []byte { b = bytes.Clone(b); b[i] ^= 1; return b }
	whole := encode(t, doubtTo, doubtTo, nil, c.db[doubtTo-1])
	args := []string{fmt.Sprint(c.seq[doubtTo-1]), waitingTXID}
	type store = map[string][]byte
	for _, x := range []struct {
		name         string
		image        []byte // nil: a missing image
		once, always store  // what the store returns for a file at its first read, and at every read
		doubt        string // why verify reseeds
	}{
		{"sound", seed, nil, nil, ""},
		{"image missing", nil, nil, nil, "no such file"},
		{"image changed", seed[:len(seed)-4096], nil, nil, "not the recorded"},
		{"image byte no other check sees", flip(seed, bytes.Index(seed, []byte(factoryVersion))), nil, nil, "not the recorded"},
		{"a read fails once", seed, store{k: nil}, nil, "status 404"},
		{"damaged at its first read", seed, store{k: flip(last, n/2)}, nil, level0Key(doubtTo)},
		{"corrupt", seed, nil, store{k: flip(last, n/2)}, level0Key(doubtTo)},
		{"removed", seed, nil, store{k: nil}, "status 404"},
		{"truncated", seed, nil, store{k: last[:n-1]}, level0Key(doubtTo)},
		{"swapped for an older file", seed, nil, store{k: sound[before]}, "holds positions"},
		{"reordered", seed, nil, store{k: sound[before], before: last}, "holds positions"},
		{"every page", seed, nil, store{k: whole}, ""},
		{"every page, image missing", nil, nil, store{k: whole}, "no such file"},
	} {
		files := maps.Clone(sound)
		maps.Copy(files, x.always)
		st, _, restored := c.doubted(t, files, x.once, 1)
		if err := os.WriteFile(st.imagePath(), x.image, 0o600); err != nil {
			t.Fatal(err)
		} else if x.image == nil {
			_ = os.Remove(st.imagePath())
		}
		out, err := verify(st, args)
		want := ""
		if x.doubt != "" {
			want = publishedTXID + "\n"
		}
		if stops := bytes.Equal(x.always[k], whole); x.always != nil {
			if err == nil || !strings.Contains(err.Error(), x.doubt) || errors.Is(err, errWholeDatabase) != stops || (st.Stopped != "") != stops || st.Proven != nil || restored() != want {
				t.Fatalf("%s: %v %v, proven %v, stopped %q, restored %q; want the group unresolved", x.name, out, err, st.Proven, st.Stopped, restored())
			}
			if stops {
				refusesLaterSteps(t, st, errWholeDatabase)
				continue
			}
			maps.Copy(files, sound)
			x.doubt, want = "no such file", want+want // the image is gone, so this reseeds too
			out, err = verify(st, args)
		}
		if doubt, _ := out["reseeded"].(string); err != nil || !strings.Contains(doubt, x.doubt) || (doubt == "") != (want == "") || restored() != want {
			t.Fatalf("%s: %v %v, restored %q, want a reseed after %q", x.name, out, err, restored(), x.doubt)
		}
		if got, _ := fileSHA256(st.imagePath()); got != c.digest(doubtTo) || *st.Proven != (position{c.seq[doubtTo-1], doubtTo, got}) {
			t.Errorf("%s: image %s, proven %+v, want a stock restore of the position", x.name, got, st.Proven)
		}
	}
}

// A reseed and an audit both need the record and the restored file to have the published digest, and each says what is
// wrong. Only a reseed that restores another digest stops the run. An audit lets the record move on, and leaves the
// image and the saved state alone.
func TestReseedAndAuditTakeOnlyThePublishedImage(t *testing.T) {
	c := newChain(t)
	at, sum, other := c.seq[doubtAt-1], c.digest(doubtAt), c.digest(2)
	const differs, failed = "digest of sequence 1 differs", "failed: litestream restore: exit status 1: cp:"
	for _, x := range []struct {
		name          string
		record        position
		stock         []byte // what the stock tool restores
		expected      string // the digest that the audit is given
		reseed, audit string // the refusal of each, or none
	}{
		{"sound", position{at, doubtAt, sum}, c.db[2], sum, "", ""},
		{"a newer record", position{at + 1, 5, c.digest(5)}, c.db[2], sum, "publishes sequence 2", ""},
		{"an older record", position{at - 1, doubtAt, sum}, c.db[2], sum, "publishes sequence 0", "publishes sequence 0"},
		{"another position", position{at, 2, sum}, c.db[2], sum, "at 0000000000000002, not", "at 0000000000000002, not"},
		{"another digest in the record", position{at, doubtAt, other}, c.db[2], sum, differs, differs},
		{"another Factory's record", position{at, doubtAt, sum}, c.db[2], sum, "no receipt of this run", "no receipt of this run"},
		{"another lineage's record", position{at, doubtAt, sum}, c.db[2], sum, "no receipt of this run", "no receipt of this run"},
		{"no receipt", position{at, doubtAt, ""}, c.db[2], sum, "no receipt of this run", "no receipt of this run"},
		{"nothing restored", position{at, doubtAt, sum}, nil, sum, failed, failed},
		{"another digest restored", position{at, doubtAt, sum}, c.db[1], sum, "restores as " + other, "restores as " + other},
		{"another expected digest", position{at, doubtAt, sum}, c.db[2], other, "", differs},
		{"another expected digest, newer record", position{at + 1, 5, sum}, c.db[2], other, "publishes", "published as " + other + " and restores as " + sum},
	} {
		files := c.stored()
		st, stock, _ := c.doubted(t, files, nil, 1)
		writer := *st
		if x.name == "another Factory's record" {
			writer.Factory = "fac_" + strings.Repeat("2", 32)
		} else if x.name == "another lineage's record" {
			writer.Lineage = strings.Repeat("e", 32)
		}
		files["b/p/"+coordinationKey] = recordOf(t, &writer, x.record)
		err := errors.Join(st.save(), os.WriteFile(filepath.Join(stock, publishedTXID), x.stock, 0o600))
		if x.stock == nil {
			err = os.Remove(filepath.Join(stock, publishedTXID))
		}
		saved, rerr := os.ReadFile(filepath.Join(st.Dir, "state.json"))
		if err := errors.Join(err, rerr); err != nil {
			t.Fatal(err)
		}
		refused := func(verb string, out map[string]any, err error, reason string) {
			if (err == nil) != (reason == "") || err != nil && !strings.Contains(err.Error(), reason) {
				t.Errorf("%s: %s gave %v %v, want a refusal naming %q", x.name, verb, out, err, reason)
			}
		}
		out, err := auditStep(st, []string{fmt.Sprint(at), publishedTXID, x.expected})
		refused("audit", out, err, x.audit)
		if err == nil && (out["auditSeq"] != at || out["auditTxid"] != publishedTXID || out["expectedImage"] != sum || out["restoredImage"] != sum) {
			t.Errorf("%s: the audit reports %v", x.name, out)
		}
		after, _ := os.ReadFile(filepath.Join(st.Dir, "state.json"))
		image, _ := fileSHA256(st.imagePath())
		if left, _ := filepath.Glob(filepath.Join(st.Dir, "*.db")); !bytes.Equal(saved, after) || image != sum || len(left) != 1 {
			t.Errorf("%s: the audit changed the saved state or the image, or left a file: %v", x.name, left)
		}
		_ = os.Remove(st.imagePath())
		out, err = verify(st, []string{fmt.Sprint(c.seq[doubtTo-1]), waitingTXID})
		refused("verify", out, err, x.reseed)
		if left, _ := filepath.Glob(filepath.Join(st.Dir, "*.db")); (st.Stopped != "") != strings.HasPrefix(x.reseed, "restores as") || (st.Proven == nil) != (err != nil) || err != nil && len(left) != 0 {
			t.Errorf("%s: stopped %q, proven %v, left %v", x.name, st.Stopped, st.Proven, left)
		}
		if st.Stopped != "" {
			refusesLaterSteps(t, st, errMismatch)
		}
	}
}

// An audit beside a verify that reseeds, through their verbs, with both restores under way at once: both finish, and
// each is charged its own requests.
func TestAuditBesideAReseed(t *testing.T) {
	c := newChain(t)
	files := c.stored()
	st, _, _ := c.doubted(t, files, nil, 2)
	u, _ := url.Parse(strings.TrimSuffix(serveFiles(t, files, nil).base, "/"))
	serveRun(t, st, u)
	_ = os.Remove(st.imagePath())
	_, _ = os.Create(filepath.Join(st.Dir, "audit.db")) // what a killed step leaves
	_, _ = os.Create(filepath.Join(st.Dir, "reseed.db"))
	var wg sync.WaitGroup
	run := func(verb, args, key, image string, requests int64) {
		out, err := metered(verb, strings.Fields("1 "+args+" 0 0 9"))
		if err != nil || out[key] != image || out["requests"] != requests {
			t.Errorf("%s: %v %v, want image %s and %d requests", verb, out, err, image, requests)
		}
	}
	wg.Go(func() {
		run("audit", fmt.Sprint(c.seq[doubtAt-1], " ", publishedTXID, " ", c.digest(doubtAt)), "restoredImage", c.digest(doubtAt), 1)
	})
	wg.Go(func() {
		run("verify", fmt.Sprint(c.seq[doubtTo-1], " ", waitingTXID), "image", c.digest(doubtTo), 1+doubtTo-doubtAt)
	})
	wg.Wait()
}
