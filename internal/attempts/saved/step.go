package saved

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/store"
)

// Said is what the steps after the claim say. A step names what it adds, and may repeat what is saved.
type Said struct {
	Create    *Create   `json:"create,omitempty"`
	Keeps     []string  `json:"keeps,omitempty"` // what outlasts the container and belongs to the attempt's user, and what workerdocker names
	Container string    `json:"container,omitempty"`
	Unknown   string    `json:"unknown,omitempty"`
	Started   time.Time `json:"started,omitzero"`
	Pane      *Pane     `json:"pane,omitempty"`
	PaneLost  string    `json:"pane_lost,omitempty"`
	Exit      *Exit     `json:"exit,omitempty"`
}

// Create is what a container of this attempt is recognised by: its name, its labels, and the digest of its settings.
type Create struct {
	Name     string   `json:"name"`
	Labels   []string `json:"labels"`
	Settings string   `json:"settings"`
}

// Pane is the terminal that shows the container, or only that there is none.
type Pane struct {
	None     bool     `json:"-"`
	Server   Process  `json:"server"`
	Pane     string   `json:"pane_id"`
	Terminal string   `json:"terminal_id"`
	Process  Process  `json:"process"`
	Argv     []string `json:"argv"`
}

// Process is one process, told apart from a later one with its number by when it started.
type Process struct {
	PID   int64  `json:"pid"`
	Start string `json:"start"`
}

// Exit is how the container ended, or only that it is gone.
type Exit struct {
	Gone     bool      `json:"-"`
	Finished time.Time `json:"finished"`
	Code     int64     `json:"code"`
}

type (
	plainPane Pane
	plainExit Exit
)

func (p Pane) MarshalJSON() ([]byte, error) { return worded(p.None, "NONE", plainPane(p)) }
func (e Exit) MarshalJSON() ([]byte, error) {
	e.Finished = e.Finished.UTC()
	return worded(e.Gone, "GONE", plainExit(e))
}
func (p *Pane) UnmarshalJSON(b []byte) error { return unworded(b, "NONE", &p.None, (*plainPane)(p)) }
func (e *Exit) UnmarshalJSON(b []byte) error { return unworded(b, "GONE", &e.Gone, (*plainExit)(e)) }

func worded(is bool, word string, v any) ([]byte, error) {
	if is {
		v = word
	}
	return json.Marshal(v)
}

func unworded(b []byte, word string, is *bool, v any) error {
	if *is = string(b) == strconv.Quote(word); *is {
		return nil
	}
	return json.Unmarshal(b, v)
}

// becomes is the state that a step brings its attempt to. The others leave it as it is.
var becomes = map[string]string{"SEEN_RUNNING": "RUNNING", "ENDED": "DRAINING"}

// Step saves the next step of an attempt's launch, and what the attempt becomes by it. The step after it may only be
// taken once the answer is Released. A later generation than the one that claimed the attempt may save what it saw of
// the launch, but not arm a create or a start. Nobody arms one for a closed attempt: it is draining or terminated,
// cancelled, or has a successor. What was seen of it is saved, and its state only ever goes forward. While a received
// message of the attempt waits for its answer, "ENDED" is refused, and so it is once the attempt is closed. A
// repeated command is as in Bind.
func (k *Keeper) Step(ctx context.Context, c store.Command, attempt, step string, said Said) (publication.Answer, error) {
	said.Started = said.Started.UTC()
	c.Type, c.TypeVersion, c.RequestDigest = StepType, 1, digest(attempt, step, said)
	return k.Lane.Submit(ctx, c, func(v *store.View) (store.Write, error) {
		l, found, err := launched(ctx, v, attempt)
		a, err2 := look(ctx, v, attempt)
		b, err3 := json.Marshal(said)
		if err := errors.Join(err, err2, err3); err != nil {
			return store.Write{}, err
		}
		if !found {
			return store.Write{}, store.ErrStep
		}
		arms := strings.HasSuffix(step, "_ARMED")
		switch {
		case k.Generation < l.Generation || k.Generation > l.Generation && arms:
			return store.Write{}, ErrGeneration
		case arms && !a.open():
			return store.Write{}, ErrClosed
		case step == "ENDED" && a.State != "ADMITTED" && a.State != "RUNNING":
			return store.Write{}, ErrClosed // its cleanup may have stopped the container, so the exit says nothing about it
		case step == "ENDED" && k.waits(attempt):
			return store.Write{}, ErrWaiting
		}
		if err := json.Unmarshal(b, &l.Said); err != nil { // over what is saved. The store refuses a step that changes any of that
			return store.Write{}, err
		}
		l.Step, l.Revision = step, l.Revision+1
		changes := []change{{"attempt_launch." + strings.ToLower(step), l}}
		if to := becomes[step]; to != "" && (a.State == "ADMITTED" || a.State == "RUNNING") {
			rec, err := next(ctx, v, attempt)
			if err != nil {
				return store.Write{}, err
			}
			rec["state"] = to
			changes = append(changes, change{"worker_attempt." + strings.ToLower(to), rec})
		}
		return written(nil, changes...)
	})
}

// Received says that a message of an attempt was received whole. Until answered is called, the attempt can't end.
func (k *Keeper) Received(attempt string) (answered func()) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.received == nil {
		k.received = map[string]int{}
	}
	k.received[attempt]++
	return sync.OnceFunc(func() {
		k.mu.Lock()
		defer k.mu.Unlock()
		if k.received[attempt]--; k.received[attempt] == 0 {
			delete(k.received, attempt)
		}
	})
}

func (k *Keeper) waits(attempt string) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.received[attempt] > 0
}

// next is the next revision of an attempt's record, still without its change. look has checked it.
func next(ctx context.Context, v *store.View, attempt string) (map[string]any, error) {
	raw, _, err := v.Record(ctx, attempt)
	if err != nil {
		return nil, err
	}
	a, err := members(raw)
	if err == nil {
		n, _ := a["revision"].(json.Number).Int64()
		a["revision"] = n + 1
		delete(a, "provenance") // the writer's
	}
	return a, err
}
