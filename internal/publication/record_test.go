package publication

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/blac9216/PriFly/internal/storage"
)

// cell is a storage with one object.
type cell struct {
	body []byte
	tag  string
}

func (*cell) Place(context.Context) (func(), error) { return func() {}, nil }

func (c *cell) Send(_ context.Context, r storage.Request) (storage.Answer, error) {
	if r.Create && c.body != nil {
		return storage.Answer{Status: 412}, nil
	} else if r.Create {
		c.body = r.Body
		return storage.Answer{Status: 200}, nil
	}
	return storage.Answer{Status: 200, Tag: c.tag, Body: c.body[:min(int64(len(c.body)), r.Limit)]}, nil
}

func begun() *Coordination {
	sum := func(of string) string { return strings.Repeat(of, 64) }
	return &Coordination{Kind: "coordination_record", Version: 2, Factory: tid("fac", 1), Generation: 7, Lifecycle: "ACTIVE", Sequence: 4, TXID: fmt.Sprintf("%016x", 104), Lineage: "l", Prefix: "db/1/", Update: tid("upd", 1),
		Receipt: &Receipt{Kind: "FULL", Lineage: "l", TXID: fmt.Sprintf("%016x", 104), First: 4, Last: 4, Members: []Member{}, Image: sum("4"), Tools: Tools{sum("a"), sum("b"), "r v1"}}}
}

func TestTheFirstRecordIsStoredOnce(t *testing.T) {
	c, first, other := &cell{tag: "a"}, begun(), begun()
	other.Update = tid("upd", 2)
	for range 2 {
		if err := Begin(t.Context(), c, "k", first); err != nil {
			t.Fatal(err)
		}
	}
	if err := Begin(t.Context(), c, "k", other); !errors.Is(err, storage.ErrOtherBytes) {
		t.Errorf("begun again: %v", err)
	}
	later, taken := begun(), begun()
	later.Replaces, taken.Predecessor = &other.Update, &Predecessor{tid("upd", 0), 6, 4, first.TXID, "l", "db/0/", first.Receipt}
	taken.Receipt, taken.Lifecycle = nil, "INITIALIZING"
	for _, bad := range []*Coordination{later, taken} {
		if _, err := bad.encode(); err != nil || Begin(t.Context(), &cell{tag: "a"}, "k", bad) == nil {
			t.Errorf("a first record that comes after another: %v", err)
		}
	}
	if got, tag, err := ReadRecord(t.Context(), c, "k"); err != nil || tag != "a" || got.Update != first.Update {
		t.Errorf("%+v, %q, %v", got, tag, err)
	}
	for what, c := range map[string]*cell{"without a tag": {body: c.body}, "of another object": {[]byte("{}"), "a"}} {
		if _, _, err := ReadRecord(t.Context(), c, "k"); err == nil {
			t.Errorf("a record %s", what)
		}
	}
}

func TestTheRecordIsCheckedBothWays(t *testing.T) {
	for what, change := range map[string]func(c *Coordination){
		"another position": func(c *Coordination) { c.Receipt.TXID = fmt.Sprintf("%016x", 1) },
		"another sequence": func(c *Coordination) { c.Sequence++ },
		"another lineage":  func(c *Coordination) { c.Receipt.Lineage = "m" },
		"a member left out": func(c *Coordination) {
			c.Receipt.Kind = "INCREMENTAL"
			c.Receipt.First = 3
			c.Receipt.Members = []Member{{tid("cmd", 4), c.Receipt.Image}}
		},
		"no order":                func(c *Coordination) { c.Receipt.First = 5 },
		"no members":              func(c *Coordination) { c.Receipt.Kind = "INCREMENTAL" },
		"no receipt anywhere":     func(c *Coordination) { c.Receipt = nil },
		"members in a full check": func(c *Coordination) { c.Receipt.Members = []Member{{tid("cmd", 4), c.Receipt.Image}} },
		"17 members": func(c *Coordination) {
			c.Receipt.Kind, c.Receipt.First, c.Receipt.Last, c.Sequence = "INCREMENTAL", 4, 20, 20
			c.Receipt.Members = slices.Repeat([]Member{{tid("cmd", 4), c.Receipt.Image}}, 17)
		},
		"no image":      func(c *Coordination) { c.Receipt.Image = "" },
		"no Factory":    func(c *Coordination) { c.Factory = "" },
		"no prefix":     func(c *Coordination) { c.Prefix = "/" },
		"no generation": func(c *Coordination) { c.Generation = 0 },
		"no update":     func(c *Coordination) { c.Update = "" },
		"a free state":  func(c *Coordination) { c.Lifecycle = "RETIRED" },
		"a takeover that opened": func(c *Coordination) {
			c.Lifecycle, c.Takeovers = "INITIALIZING", []Taken{{7, tid("stg", 1), "x"}}
		},
		"a takeover that is over": func(c *Coordination) { c.Takeovers = []Taken{{7, tid("stg", 1), "x"}} },
	} {
		c := begun()
		if change(c); true {
			if _, err := c.encode(); err == nil {
				t.Errorf("%s: written", what)
			}
		}
	}
	c := begun()
	c.Predecessor = &Predecessor{tid("upd", 0), 6, 4, c.TXID, "l", "db/0/", c.Receipt}
	c.Receipt, c.Lifecycle, c.Lineage = nil, "INITIALIZING", "m" // the lineage and the prefix are its own
	b, err := c.encode()
	if err != nil {
		t.Fatal(err)
	}
	for what, change := range map[string]func(p *Predecessor){"position": func(p *Predecessor) { p.TXID = fmt.Sprintf("%016x", 1) }, "sequence": func(p *Predecessor) { p.Sequence++ }, "lineage": func(p *Predecessor) { p.Lineage = "m" }} {
		n, p := *c, *c.Predecessor
		change(&p)
		n.Predecessor = &p
		if _, err := n.encode(); err == nil {
			t.Errorf("a predecessor whose receipt is of another %s", what)
		}
	}
	for what, change := range map[string]func(n *Coordination){
		"another sequence":          func(n *Coordination) { n.Sequence = 99 },
		"another position":          func(n *Coordination) { n.TXID = fmt.Sprintf("%016x", 1) },
		"the same generation":       func(n *Coordination) { n.Generation = 6 },
		"active":                    func(n *Coordination) { n.Lifecycle = "ACTIVE" },
		"the predecessor's receipt": func(n *Coordination) { n.Receipt, n.Lineage = n.Predecessor.Receipt, "l" },
		"another takeover":          func(n *Coordination) { n.Takeovers = []Taken{{8, tid("stg", 1), "x"}} },
		"a takeover left out":       func(n *Coordination) { n.Generation, n.Takeovers = 8, []Taken{{7, tid("stg", 1), "x"}} },
	} {
		n := *c
		change(&n)
		if _, err := n.encode(); err == nil {
			t.Errorf("before its first publication: %s", what)
		}
	}
	next := *c.Predecessor.Receipt
	next.Lineage = "m"
	next.Kind, next.First, next.Last, next.TXID, next.Members = "INCREMENTAL", 5, 20, fmt.Sprintf("%016x", 120), slices.Repeat([]Member{{tid("cmd", 5), next.Image}}, 16)
	c.Takeovers = []Taken{{7, tid("stg", 1), "x"}}
	n := c.after(&next)
	full, err := n.encode()
	if got, _, err2 := ReadRecord(t.Context(), &cell{full, "a"}, "k"); err != nil || err2 != nil || len(got.Receipt.Members) != 16 || n.Lifecycle != "ACTIVE" || *n.Replaces != c.Update || n.Update == c.Update || n.Predecessor.Receipt != nil || n.Predecessor.Prefix != "db/0/" || n.Takeovers != nil || c.Predecessor.Receipt == nil {
		t.Errorf("after a takeover: %+v, %v, %v", n, err, err2)
	}
	of, other, later := &Receipt{Last: 5, Members: []Member{{"c", "d"}}}, &Receipt{Last: 5, Members: []Member{{"c", "e"}}}, &Receipt{Last: 6, Members: []Member{{"c", "d"}}}
	if n := c.after(of); c.holds(7, &Receipt{}) || !n.holds(7, of) || n.holds(8, of) || n.holds(7, other) || n.holds(7, later) {
		t.Error("a record holds exactly the group that its receipt proves, by its own generation")
	}
	for _, bad := range []string{string(b[:len(b)-1]) + `,"z":1}`, strings.Replace(string(b), `"db/0/"`, `"db/0/","x":1`, 1), string(b) + "\n", string(b[1:]), strings.Replace(string(b), `"schema_version":2`, `"schema_version":1`, 1),
		strings.Replace(string(b), `"published_application_sequence":4,"receipt":null`, `"published_application_sequence":99,"receipt":null`, 1), strings.Replace(string(b), c.TXID+`","update_id":"`+c.Update, c.Update[4:20]+`","update_id":"`+c.Update, 1)} {
		if _, err := decodeCoordination([]byte(bad)); err == nil {
			t.Errorf("read: %s", bad)
		}
	}
}
