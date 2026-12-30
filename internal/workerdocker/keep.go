//go:build linux

package workerdocker

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/blac9216/PriFly/internal/attempts/saved"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/query"
	"github.com/blac9216/PriFly/internal/store"
)

// The command types. Neither declares what it needs, so each publishes alone and is decided on the published state.
const (
	ArmType  = "worker_docker.arm"
	SeenType = "worker_docker.seen"
)

// Types is what the lane must know of them. What was seen, or is gone, is saved at the storage limit too: else nothing could be cleaned up there.
func Types() map[string]publication.Type {
	return map[string]publication.Type{ArmType: {}, SeenType: {Control: true}}
}

// Uses is what an attempt's launch keeps if it may use the Workers' engine, and Image with a digest behind it each image
// that PriFly loads for it.
const Uses, Image = "docker", "image/"

// most is how many containers an attempt may have at once, how many networks, and how many volumes.
const most = 8

var (
	ErrClosed = errors.New("the attempt is closed, or was never allowed to use Docker")
	ErrMost   = fmt.Errorf("an attempt may have at most %d containers, as many networks and as many volumes", most)
	ErrName   = errors.New("the attempt has a container of this name")
)

// Container is worker_container.1.json, without what the writer adds.
type Container struct {
	Kind          string `json:"kind"`
	SchemaVersion int    `json:"schema_version"`
	ID            string `json:"id"`
	Revision      int64  `json:"revision"`
	Attempt       Owner  `json:"attempt"`
	Generation    int64  `json:"generation"`
	Engine        string `json:"engine"`
	Name          string `json:"name"`
	Settings      string `json:"settings"`
	Container     string `json:"container,omitempty"`
	Step          string `json:"step"`
}

// Owner names the attempt that a container is for.
type Owner struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

// Keeper saves the steps.
type Keeper struct {
	Lane       *publication.Lane
	Published  *query.Snapshot
	Generation int64 // Factory's current one
	Actor      string
}

func newID(prefix string) string {
	var v [16]byte
	rand.Read(v[:]) // never fails: the program stops if the system gives no random bytes
	return prefix + "_" + hex.EncodeToString(v[:])
}

// Live is every published container that is not proved gone.
func (k *Keeper) Live(ctx context.Context) (all []Container, err error) {
	err = k.Published.Read(func(v *store.View) (err error) { all, err = live(ctx, v); return err })
	return all, err
}

func live(ctx context.Context, v *store.View) (all []Container, err error) {
	records, err := v.WorkerContainers(ctx)
	for _, b := range records {
		var c Container
		err = errors.Join(err, json.Unmarshal(b, &c))
		all = append(all, c)
	}
	return all, err
}

// may says whether a create or a start may be armed for the attempt: this generation claimed it, it is open, and its
// launch says that it may use Docker.
func (k *Keeper) may(ctx context.Context, v *store.View, attempt string) error {
	l, open, err := saved.Open(ctx, v, attempt, k.Generation)
	if err == nil && !(open && slices.Contains(l.Keeps, Uses)) {
		err = ErrClosed
	}
	return err
}

// May says whether anything may be made for the attempt now. A network and a volume have no steps of their own.
func (k *Keeper) May(ctx context.Context, attempt string) error {
	return k.Published.Read(func(v *store.View) error { return k.may(ctx, v, attempt) })
}

// Create arms the making of a container for the attempt, on the engine with this ID. Only once it returns without an
// error may the engine be asked. After an error the step may still be published, and nobody asks for that container.
func (k *Keeper) Create(ctx context.Context, attempt, engine, name, settings string) (Container, error) {
	c := Container{Kind: "worker_container", SchemaVersion: 1, ID: newID("wct"), Revision: 1, Attempt: Owner{"worker_attempt", attempt},
		Generation: k.Generation, Engine: engine, Name: name, Settings: settings, Step: "CREATE_ARMED"}
	return k.save(ctx, ArmType, c, func(v *store.View) (Container, error) {
		all, err := live(ctx, v)
		if err := errors.Join(err, k.may(ctx, v, attempt)); err != nil {
			return c, err
		}
		all = slices.DeleteFunc(all, func(o Container) bool { return o.Attempt != c.Attempt })
		if slices.ContainsFunc(all, func(o Container) bool { return o.Name == name }) {
			return c, ErrName
		} else if len(all) >= most {
			return c, ErrMost
		}
		return c, nil
	})
}

// Step saves the next step of c, over what is saved of it now, and returns it. container is its ID in the engine, which
// CREATE_OBSERVED adds. START_ARMED is asked for like a create. What was seen, or is gone, is saved in any case.
func (k *Keeper) Step(ctx context.Context, c Container, step, container string) (Container, error) {
	kind := SeenType
	if step == "START_ARMED" {
		kind = ArmType
	}
	c.Step, c.Container = step, container
	return k.save(ctx, kind, c, func(v *store.View) (was Container, err error) {
		b, found, err := v.Record(ctx, c.ID)
		if err == nil && !found {
			err = store.ErrStep
		}
		if err == nil {
			err = json.Unmarshal(b, &was)
		}
		if err == nil && kind == ArmType {
			err = k.may(ctx, v, was.Attempt.ID)
		}
		if was.Revision, was.Step = was.Revision+1, step; container != "" {
			was.Container = container
		}
		return was, err
	})
}

// save saves the container that decide returns, and returns it once that is published.
func (k *Keeper) save(ctx context.Context, kind string, request Container, decide func(*store.View) (Container, error)) (c Container, err error) {
	b, _ := json.Marshal(request) // texts and numbers never fail
	command := store.Command{ID: newID("cmd"), Type: kind, TypeVersion: 1, Actor: k.Actor, Correlation: request.Attempt.ID, Attempt: request.Attempt.ID, RequestDigest: fmt.Sprintf("%x", sha256.Sum256(b))}
	got, err := k.Lane.Submit(ctx, command, func(v *store.View) (store.Write, error) {
		if c, err = decide(v); err != nil {
			return store.Write{}, err
		}
		b, err := json.Marshal(c)
		var rec map[string]any
		d := json.NewDecoder(bytes.NewReader(b))
		d.UseNumber()
		err = errors.Join(err, d.Decode(&rec))
		return store.Write{Records: []map[string]any{rec}, Events: []store.Event{{ID: newID("evt"), Type: "worker_container." + strings.ToLower(c.Step), TypeVersion: 1,
			Subject: store.Ref{Kind: c.Kind, ID: c.ID, Revision: c.Revision}}}}, err
	})
	if err == nil && got.Disposition != publication.Released {
		err = fmt.Errorf("the step is not published: %v", got.Disposition)
	}
	return c, err
}
