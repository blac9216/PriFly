package r2transport

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

// Room is what requests may use up. Requests counts the writes too.
type Room struct {
	Bytes            int64
	Writes, Requests int
}

func (r Room) less(o Room) Room {
	return Room{r.Bytes - o.Bytes, r.Writes - o.Writes, r.Requests - o.Requests}
}

// Holds reports whether parts fit into r together.
func (r Room) Holds(parts ...Room) bool {
	for _, p := range parts {
		r = r.less(p)
	}
	return !r.negative()
}

func (r Room) negative() bool { return r.Bytes < 0 || r.Writes < 0 || r.Requests < 0 }

// Class is what a grant is for.
type Class string

// The classes of grants. A standby grant is a control grant that names no adapter until one claims it.
const (
	Ordinary Class = "ORDINARY"
	Control  Class = "CONTROL"
	Standby  Class = "STANDBY"
)

// grantLife is the longest that a grant lasts, and most is the most that one of each class holds (P12b).
const grantLife = 10 * time.Minute

var most = map[Class]Room{
	Ordinary: {1 << 30, 4096, 10_000},
	Control:  {768 << 20, 3072, 24_576},
	Standby:  {768 << 20, 3072, 24_576},
}

// Most is the most that one grant of a class holds.
func Most(c Class) Room { return most[c] }

// Grant is a finite permission to send, as it was published.
type Grant struct {
	ID         string
	Generation int64
	Adapter    string // the one that may use it
	Class      Class
	Prefixes   []string
	Room
	Until time.Time // nothing new is reserved from then on. Its time runs from its opening, so whoever opens it sets this. A standby grant has none before its claim: Account.Claimed sets it
}

// ErrNoRoom says that a request or a reservation goes beyond what is left, and nothing was sent.
var ErrNoRoom = errors.New("beyond what the storage grant allows")

// Adapter is one incarnation of the transport's accounting. Its name is new at every start, and what it has charged is
// only in its memory. So no grant outlives it: a later one can't open it again, and it counts as spent in full.
type Adapter struct {
	Name       string
	Generation int64

	// Short, if set, is told when a grant has no room for a reservation, or no time. It says if a new one would help: if
	// not, the reservation is refused as too large too. Set it before the first grant is opened. Reserve calls it, so it
	// must not wait for a lock that is held while a grant is asked.
	Short func(grant *Account, asked Room) bool

	mu     sync.Mutex
	opened map[string]bool
}

// Open starts to use a published grant, once.
func (a *Adapter) Open(g Grant) (*Account, error) {
	limit, known := most[g.Class]
	switch {
	case !known || g.ID == "" || len(g.Prefixes) == 0 || slices.Contains(g.Prefixes, ""):
		return nil, fmt.Errorf("grant %q names no class, ID or prefix", g.ID)
	case g.Adapter == "" || g.Adapter != a.Name || g.Generation != a.Generation:
		return nil, fmt.Errorf("grant %s is for adapter %q of generation %d, not for %q of %d", g.ID, g.Adapter, g.Generation, a.Name, a.Generation)
	case g.negative() || limit.less(g.Room).negative():
		return nil, fmt.Errorf("grant %s is larger than a grant may be", g.ID)
	case g.Class == Standby && !g.Until.IsZero() || g.Class != Standby && !lasts(g.Until):
		return nil, fmt.Errorf("grant %s is over, or lasts too long", g.ID)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.opened[g.ID] {
		return nil, fmt.Errorf("grant %s is in use already", g.ID)
	}
	if a.opened == nil {
		a.opened = map[string]bool{}
	}
	a.opened[g.ID] = true
	return &Account{Class: g.Class, mu: new(sync.Mutex), prefixes: slices.Clone(g.Prefixes), until: g.Until, all: g.Room, left: g.Room, unsent: map[string]int64{}, out: new(int), short: a.Short, most: limit}, nil
}

func lasts(until time.Time) bool { return time.Now().Before(until) && time.Until(until) <= grantLife }

// Claimed starts the time of a standby grant, once its claim is stored.
func (a *Account) Claimed(until time.Time) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.from != nil || !a.until.IsZero() || !lasts(until) {
		return errors.New("only a standby grant starts later, once, and for as long as a grant may last")
	}
	a.until = until
	return nil
}

// Holds reports whether so much is left.
func (a *Account) Holds(r Room) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.left.Holds(r)
}

// Account is what is left of a grant, or of a part that was reserved from it. A part shares its grant's lock.
type Account struct {
	Class    Class // of a grant itself. A part has none
	mu       *sync.Mutex
	from     *Account // nil: a grant itself
	prefixes []string
	until    time.Time // zero in a part: it outlives its grant's deadline
	all      Room      // at the start
	left     Room
	each     int // how often one file may be written in it and its own parts, or 0 for any number
	written  map[string]int
	ends     map[Asked]End
	asking   map[Asked]int // how often each is under way
	closed   bool
	unsent   map[string]int64 // how large each file is that was not stored when it was last sent, or had no room
	out      *int             // of the whole grant: its open parts, and the requests that are under way
	short    func(*Account, Room) bool
	most     Room // of a new grant. In a part neither is set
}

// Reserve takes room out, which nothing else can then use. each is how often one file may be written there, if not 0.
// If ErrNoRoom is ErrTooLarge too, waiting for a new grant is no use.
func (a *Account) Reserve(r Room, each int) (*Account, error) {
	part, err := a.reserve(r, each)
	if err != nil && a.short != nil && each >= 0 && !r.negative() && (!a.most.Holds(r) || !a.short(a, r)) {
		err = fmt.Errorf("%w: %w", ErrTooLarge, err)
	}
	return part, err
}

func (a *Account) reserve(r Room, each int) (*Account, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.open(); err != nil {
		return nil, err
	}
	if left := a.left.less(r); each < 0 || r.negative() || left.negative() {
		return nil, fmt.Errorf("%w: %+v is asked for, and %+v is left", ErrNoRoom, r, a.left)
	}
	a.left = a.left.less(r)
	*a.out++
	return &Account{mu: a.mu, from: a, prefixes: a.prefixes, all: r, left: r, each: each, written: map[string]int{}, ends: map[Asked]End{}, asking: map[Asked]int{}, unsent: map[string]int64{}, out: a.out}, nil
}

func (a *Account) open() error {
	if a.closed || !a.until.IsZero() && !time.Now().Before(a.until) {
		return fmt.Errorf("%w: it is over", ErrNoRoom)
	}
	return nil
}

// Release ends a part. What it did not charge goes back to where it came from, or to what is still open above that.
func (a *Account) Release() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.from != nil && !a.closed {
		*a.out--
		to := a.from
		for to.closed && to.from != nil {
			to = to.from
		}
		to.left = to.left.less(Room{-a.left.Bytes, -a.left.Writes, -a.left.Requests})
	}
	a.closed = true
}

// Charge takes a request's whole size, before it is sent. Nothing ever gives it back, whatever becomes of the request.
// ended must be told once how the request ended.
func (a *Account) Charge(r Request) (ended func(Record), err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.open(); err != nil {
		return nil, err
	}
	use, key := Room{int64(len(r.Body)), 0, 1}, r.Key
	if r.Key == "" { // a listing
		key = r.Query.Get("prefix")
	}
	if !slices.ContainsFunc(a.prefixes, func(p string) bool { return strings.HasPrefix(key, p) }) {
		return nil, fmt.Errorf("%w: %q is outside its prefixes", ErrNoRoom, key)
	}
	if r.Method == "PUT" {
		use.Writes, a.unsent[r.Key] = 1, use.Bytes
		for p := a; p != nil; p = p.from {
			if p.each > 0 && p.written[r.Key] >= p.each {
				return nil, fmt.Errorf("%w: %q was sent %d times", ErrNoRoom, r.Key, p.each)
			}
		}
	}
	if a.left.less(use).negative() {
		return nil, fmt.Errorf("%w: %+v is needed, and %+v is left", ErrNoRoom, use, a.left)
	}
	a.left = a.left.less(use)
	for p := a; p.from != nil; p = p.from {
		p.written[r.Key] += use.Writes
	}
	*a.out++
	asked := Asked{r.Method, r.Key, canonicalQuery(r.Query), r.Header.Get("Range")}
	if a.from != nil {
		a.asking[asked]++
	}
	return func(rec Record) { a.end(asked, rec) }, nil
}

// Spent says what the requests of a whole grant were charged, once that can't change any more: its time is over, no part
// of it is open, and no request is under way. Until then all of it counts.
func (a *Account) Spent() (used Room, final bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.from != nil || a.until.IsZero() || time.Now().Before(a.until) || *a.out > 0 {
		return a.all, false
	}
	return a.all.less(a.left), true
}
