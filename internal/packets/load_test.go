package packets

import (
	"bytes"
	"reflect"
	"testing"

	"github.com/blac9216/PriFly/internal/results"
	"github.com/blac9216/PriFly/prompts"
)

// What was saved gives the same manifest again, also what its results are held to.
func TestLoad(t *testing.T) {
	for _, who := range prompts.Jobs() {
		m := built(t, who, assigned(t, who), formats(t, contentsA, false))
		got, err := Load(m.JSON, m.Digest, m.Instructions)
		if err != nil || !reflect.DeepEqual(got, m) || got.ForDispatch() != nil || got.Job() != who || got.Subject() != m.promise.Subject {
			t.Errorf("%s: %v\n%+v\n%+v", who, err, got.promise, m.promise)
		}
	}
	who := prompts.Jobs()[0]
	m := built(t, who, assigned(t, who), formats(t, contentsA, false))
	for name, refused := range map[string]func() (Manifest, error){
		"another manifest": func() (Manifest, error) {
			return Load(bytes.Replace(m.JSON, []byte(who), []byte(prompts.Jobs()[1]), 1), m.Digest, m.Instructions)
		},
		"other instructions": func() (Manifest, error) {
			return Load(m.JSON, m.Digest, append(m.Instructions[:len(m.Instructions):len(m.Instructions)], ' '))
		},
		"no instructions": func() (Manifest, error) { return Load(m.JSON, m.Digest, nil) },
		"no manifest":     func() (Manifest, error) { return Load([]byte("x"), digestOf("x"), nil) },
	} {
		if got, err := refused(); err == nil || got.Digest != "" {
			t.Error(name, err)
		}
	}
	for name, change := range map[string]func(*Assignment){"harness": func(a *Assignment) { a.Harness = nil }, "fixtures": func(a *Assignment) { a.Fixtures = nil }, "a real schema": func(*Assignment) {}, "any schema": func(*Assignment) {}} {
		a, known := assigned(t, who), formats(t, contentsA, name == "a real schema")
		if change(&a); name == "any schema" {
			known = new(results.Registry)
		}
		m := built(t, who, a, known)
		if _, err := Load(m.JSON, m.Digest, m.Instructions); err == nil || m.ForDispatch() == nil {
			t.Error("it may start a Worker without", name)
		}
	}
}
