//go:build linux

package routes

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/blac9216/PriFly/internal/candidate"
	"github.com/blac9216/PriFly/internal/correction"
	"github.com/blac9216/PriFly/internal/packets"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/query"
	"github.com/blac9216/PriFly/internal/results"
	"github.com/blac9216/PriFly/internal/store"
	"github.com/blac9216/PriFly/prompts"
)

// The media types of what an attempt's record names, beside its manifest. Each is there once.
const (
	instructions = "text/markdown"
	decision     = "application/vnd.prifly.route-choice+json"
	beside       = "application/vnd.prifly.given-files+json" // files that the instructions name, by name
)

// Equipper gives each attempt its Route and its instructions when it is admitted.
type Equipper struct {
	Chooser
	SignIns
	Published  *query.Snapshot
	Formats    *results.Registry
	Generation int64
	// Lasting is how long an attempt may run.
	Lasting time.Duration
	// Assign is what the attempt's packet is made from.
	Assign func(ctx context.Context, v *store.View, attempt string, s correction.Step, c Choice) (packets.Assignment, error)
	// Prefix is artifacts.Uploads's.
	Prefix string
}

// Equip is correction.Starter's.
func (e *Equipper) Equip(ctx context.Context, attempt string, s correction.Step) (out correction.Equipment, err error) {
	var c Choice
	var m packets.Manifest
	var given packets.Assignment
	choose := func(v *store.View) (Choice, error) {
		item, err := candidate.Record(ctx, v, s.Item)
		if err != nil {
			return Choice{}, err
		}
		return e.Choose(ctx, v, candidate.ID(item["project"]), s.Job, e.Now().Add(e.Lasting))
	}
	if err := e.Published.Read(func(v *store.View) (err error) {
		if c, err = choose(v); err != nil {
			return err
		}
		if given, err = e.Assign(ctx, v, attempt, s, c); err == nil {
			m, err = packets.Build(ctx, s.Job, given, e.Formats)
		}
		return err
	}); err != nil {
		return out, err
	}
	if err := m.ForDispatch(); err != nil {
		return out, err
	}
	files, err := json.Marshal(m.Beside)
	if err != nil {
		return out, err
	}
	why, err := json.Marshal(struct {
		Choice
		Content json.RawMessage `json:"content"`
	}{c, e.Table.Content(c.Name)})
	if err != nil {
		return out, err
	}
	out.Bodies = map[string]publication.Body{}
	for _, one := range []struct {
		kind string
		b    []byte
	}{{"application/json", m.JSON}, {instructions, m.Instructions}, {decision, why}, {beside, files}} {
		sum := sha256.Sum256(one.b)
		digest := hex.EncodeToString(sum[:])
		ref := map[string]any{"digest": digest, "size": json.Number(strconv.Itoa(len(one.b))), "media_type": one.kind, "location": "r2:" + e.Prefix + digest,
			"access": "Factory replica credentials", "requirement": "REQUIRED", "retention": "Recovery root"}
		if out.Bodies[digest] = (publication.Body{MediaType: one.kind, Bytes: one.b}); out.Manifest == nil {
			out.Manifest = ref
			continue
		}
		out.Artifacts = append(out.Artifacts, ref)
	}
	job, err := prompts.ForJob(s.Job)
	if err != nil {
		return out, err
	}
	out.Route, out.Scope, out.Grants = store.Ref{Kind: "route", ID: c.Route}, given.Given["assignment.scope"].Text, append([]string{"ContextRead"}, job.Tools...)
	out.Names = []store.Name{e.Table.Name(c.Name)}
	out.Still = func(ctx context.Context, v *store.View) error {
		now, err := choose(v)
		if err == nil && now.Route != c.Route {
			err = fmt.Errorf("%s was chosen, and by now it would be %s: %w", c.Name, now.Name, candidate.ErrBusy)
		}
		return err
	}
	return out, nil
}
