package publication

import (
	"bytes"
	"context"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/blac9216/PriFly/internal/storage"
	"github.com/blac9216/PriFly/internal/store"
)

//go:embed schemas
var schemaFiles embed.FS

var recordSchemas = sync.OnceValues(func() (*store.Schemas, error) { return store.CompileSchemas(schemaFiles, "schemas") })

const recordType, recordLimit = "application/json", 1 << 20

// Coordination is the coordination record: what of a Factory is published, by which generation, and the proof of it.
type Coordination struct {
	Kind        string       `json:"kind"`
	Version     int          `json:"schema_version"`
	Factory     string       `json:"factory"`
	Generation  int64        `json:"generation"`
	Lifecycle   string       `json:"lifecycle_state"`
	Sequence    int64        `json:"published_application_sequence"`
	TXID        string       `json:"txid"`
	Lineage     string       `json:"lineage"`
	Prefix      string       `json:"prefix"`
	Update      string       `json:"update_id"`
	Replaces    *string      `json:"replaces"`
	Receipt     *Receipt     `json:"receipt"`
	Predecessor *Predecessor `json:"predecessor"`
	Claim       *Claim       `json:"claim"`
	Takeovers   []Taken      `json:"takeovers,omitempty"`
}

// Claim says which adapter took the standby grant. A grant is claimed once, ever.
type Claim struct {
	Grant   string `json:"grant"`
	Adapter string `json:"adapter"`
}

// Predecessor is where the generation before ended. Its whole receipt stays there until its successor publishes.
type Predecessor struct {
	Update     string   `json:"update_id"`
	Generation int64    `json:"generation"`
	Sequence   int64    `json:"published_application_sequence"`
	TXID       string   `json:"txid"`
	Lineage    string   `json:"lineage"`
	Prefix     string   `json:"prefix"`
	Receipt    *Receipt `json:"receipt"`
}

// proves reports whether r, if there is one, is of exactly this position, and has each member.
func (r *Receipt) proves(sequence int64, lineage, txid string) error {
	if r != nil && (r.TXID != txid || r.Lineage != lineage || r.Last != sequence || r.First > r.Last || r.Kind == "INCREMENTAL" && r.Last-r.First+1 != int64(len(r.Members))) {
		return fmt.Errorf("its receipt of sequences %d to %d at %s %s, with %d members, is not of sequence %d at %s %s", r.First, r.Last, r.Lineage, r.TXID, len(r.Members), sequence, lineage, txid)
	}
	return nil
}

// succeeds reports whether c may come after p. Until c's generation publishes, what is published is still p's position, and
// only p's receipt proves it.
func (c *Coordination) succeeds(p *Predecessor) error {
	if p.Generation >= c.Generation {
		return fmt.Errorf("generation %d doesn't come after %d", c.Generation, p.Generation)
	} else if c.Receipt != nil && p.Receipt != nil {
		return errors.New("it still has its predecessor's receipt beside its own")
	} else if c.Receipt == nil && (c.Lifecycle == "ACTIVE" || c.Sequence != p.Sequence || c.TXID != p.TXID) {
		return fmt.Errorf("it is %s at sequence %d and %s with no receipt of its own, and its predecessor ended at %d and %s", c.Lifecycle, c.Sequence, c.TXID, p.Sequence, p.TXID)
	}
	for i, by := range c.Takeovers {
		if by.Generation != p.Generation+1+int64(i) || c.Generation != p.Generation+int64(len(c.Takeovers)) {
			return fmt.Errorf("its takeovers are not of each generation from %d to %d", p.Generation+1, c.Generation)
		}
	}
	return nil
}

// encode is the record's one form. It is checked before every write, and after every read.
func (c *Coordination) encode() ([]byte, error) {
	b, err := json.Marshal(c)
	if err != nil {
		return nil, err
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return nil, err
	}
	if b, err = store.Canonical(v); err != nil {
		return nil, err
	}
	_, err = decodeCoordination(b)
	return b, err
}

// ErrRecord is about a coordination record that was read and isn't one.
var ErrRecord = errors.New("the coordination record")

func decodeCoordination(b []byte) (*Coordination, error) {
	s, err := recordSchemas()
	if err != nil {
		return nil, err
	}
	c := &Coordination{}
	if err = s.ValidateRecord(b); err == nil {
		if err = json.Unmarshal(b, c); err == nil {
			err = c.Receipt.proves(c.Sequence, c.Lineage, c.TXID)
		}
	}
	if p := c.Predecessor; err == nil && p != nil {
		if err = p.Receipt.proves(p.Sequence, p.Lineage, p.TXID); err == nil {
			err = c.succeeds(p)
		}
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRecord, err)
	}
	return c, nil
}

// Begin stores the first record of a Factory. It is no error if exactly this one is there.
func Begin(ctx context.Context, t storage.Transport, key string, first *Coordination) error {
	if first.Replaces != nil || first.Predecessor != nil {
		return errors.New("a first coordination record comes after none")
	}
	b, err := first.encode()
	if err != nil {
		return err
	}
	return storage.Create(ctx, t, key, recordType, b, storage.Sends)
}

// ReadRecord returns the record and its tag, which names it in an update.
func ReadRecord(ctx context.Context, t storage.Transport, key string) (*Coordination, string, error) {
	b, tag, err := storage.ReadTagged(ctx, t, key, recordLimit)
	if err != nil {
		return nil, "", err
	}
	if tag == "" {
		return nil, "", errors.New("the coordination record came without its tag")
	}
	c, err := decodeCoordination(b)
	return c, tag, err
}

// after is the record that publishes r after c.
func (c *Coordination) after(r *Receipt) *Coordination {
	n := *c
	n.Lifecycle, n.Sequence, n.TXID, n.Receipt, n.Replaces, n.Update = "ACTIVE", r.Last, r.TXID, r, &c.Update, newUpdateID()
	n.Takeovers = nil // the publication holds their grants
	if n.Predecessor != nil {
		p := *n.Predecessor
		p.Receipt = nil // the next commit stores it
		n.Predecessor = &p
	}
	return &n
}

// holds reports whether c, which generation published, is of exactly the group that r proves, whatever update did it.
func (c *Coordination) holds(generation int64, r *Receipt) bool {
	return c.Generation == generation && c.Receipt != nil && c.Receipt.Last == r.Last && slices.Equal(c.Receipt.Members, r.Members)
}

func newUpdateID() string {
	b := make([]byte, 16)
	rand.Read(b)
	return "upd_" + hex.EncodeToString(b)
}
