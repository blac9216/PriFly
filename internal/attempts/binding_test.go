package attempts

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/blac9216/PriFly/schemas/worker"
)

var (
	expiry = time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	kinds  = []Kind{Progress, Result, ContextRequest, Blocker, ContractError}
	who    = Identity{
		Attempt: "att_" + hexes("a1"), Run: "run_" + hexes("b2"), Generation: 7,
		Role: "a role", Job: "a job/v1",
		Subject:   Subject{ID: "wi_" + hexes("c3"), Revision: 3, Digest: hexes("d4d4")},
		Manifests: Manifests{Prompt: hexes("e5e5"), Tool: hexes("f6f6"), Output: hexes("0707")},
	}
)

func hexes(s string) string { return strings.Repeat(s, 16) }

// hides fails if any value, printed in any of the usual ways, shows s.
func hides(t *testing.T, s Secret, values ...any) {
	t.Helper()
	b := s.Bytes()
	list := strings.Trim(fmt.Sprint(b), "[]")
	forms := []string{string(b), fmt.Sprintf("%x", b), fmt.Sprintf("%X", b), list, strings.ReplaceAll(list, " ", ","),
		strings.TrimSuffix(strings.TrimPrefix(fmt.Sprintf("%#v", b), "[]byte{"), "}"),
		base64.StdEncoding.EncodeToString(b), base64.RawURLEncoding.EncodeToString(b)}
	for _, v := range values {
		encoded, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		shown := []string{string(encoded)}
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%X", "%d"} {
			shown = append(shown, fmt.Sprintf(verb, v))
		}
		for _, out := range shown {
			if slices.ContainsFunc(forms, func(f string) bool { return strings.Contains(out, f) }) {
				t.Errorf("a printed %T shows the secret", v)
			}
		}
	}
}

func TestSecretIsNotPrintedOrKept(t *testing.T) {
	s, b := Bind(who, expiry, kinds...)
	hides(t, s, s, &s, b, struct{ hidden Secret }{s}, struct{ Shown *Secret }{&s}, []Secret{s}, map[string]Secret{"s": s})
}

func TestOnlyTheSecretItselfProves(t *testing.T) {
	s, b := Bind(who, expiry, kinds...)
	other, _ := Bind(who, expiry, kinds...)
	if !b.proves(s.Bytes()) {
		t.Fatal("the secret was refused")
	}
	if bytes.Equal(s.Bytes(), other.Bytes()) || bytes.Equal(s.Bytes(), make([]byte, 32)) {
		t.Fatal("the secret is not random")
	}
	var used [32]byte // a byte that is random is 0 in all of 16 secrets once in 2^128
	for range 16 {
		next, _ := Bind(who, expiry)
		for i, v := range next.Bytes() {
			used[i] |= v
		}
	}
	if bytes.IndexByte(used[:], 0) >= 0 {
		t.Errorf("some bytes are never set: %x", used)
	}
	wrong := map[string][]byte{
		"another attempt's": other.Bytes(), "nil": nil, "empty": {}, "shorter": s.Bytes()[:31],
		"longer": append(slices.Clone(s.Bytes()), 0), "its digest": b.SecretDigest[:],
	}
	for bit := range 256 {
		changed := slices.Clone(s.Bytes())
		changed[bit/8] ^= 1 << (bit % 8)
		wrong[fmt.Sprintf("bit %d changed", bit)] = changed
	}
	for name, presented := range wrong {
		if b.proves(presented) {
			t.Errorf("%s was taken as the secret", name)
		}
	}
	b.SecretDigest[31] ^= 1
	if b.proves(s.Bytes()) {
		t.Error("the digest's last byte is not compared")
	}
	if (Binding{}).proves(nil) || (Binding{}).proves(make([]byte, 32)) {
		t.Error("a binding without a digest was proved")
	}
}

// boundFields changes each bound field on its own, by the name its refusal gives.
var boundFields = map[Reason]func(*Identity){
	"attempt":          func(i *Identity) { i.Attempt = "att_" + hexes("99") },
	"run":              func(i *Identity) { i.Run = "run_" + hexes("99") },
	"generation":       func(i *Identity) { i.Generation++ },
	"role":             func(i *Identity) { i.Role = "A role" },
	"job":              func(i *Identity) { i.Job = "a job/v2" },
	"subject.id":       func(i *Identity) { i.Subject.ID = "wi_" + hexes("99") },
	"subject.revision": func(i *Identity) { i.Subject.Revision-- },
	"subject.digest":   func(i *Identity) { i.Subject.Digest = hexes("9999") },
	"manifests.prompt": func(i *Identity) { i.Manifests.Prompt = hexes("9999") },
	"manifests.tool":   func(i *Identity) { i.Manifests.Tool = hexes("9999") },
	"manifests.output": func(i *Identity) { i.Manifests.Output = hexes("9999") },
}

func TestEachBoundFieldIsCompared(t *testing.T) {
	_, b := Bind(who, expiry, kinds...)
	if got := b.differs(who); got != "" {
		t.Errorf("the bound values differ in %q", got)
	}
	for field, change := range boundFields {
		t.Run(string(field), func(t *testing.T) {
			m := who
			change(&m)
			if got := b.differs(m); got != field {
				t.Errorf("refused for %q, want %q", got, field)
			}
		})
	}
}

func TestExpiryAndAllowedKinds(t *testing.T) {
	given := []Kind{Progress, Result}
	_, b := Bind(who, expiry, given...)
	given[0] = Blocker
	for _, k := range append(slices.Clone(kinds), "", "Result") {
		want := NotAllowed
		if k == Progress || k == Result {
			want = ""
		}
		if got := b.denies(k, expiry.Add(-1)); got != want {
			t.Errorf("%q before the expiry: %q, want %q", k, got, want)
		}
	}
	for _, late := range []time.Duration{0, 1, time.Hour} {
		if got := b.denies(Result, expiry.Add(late)); got != Expired {
			t.Errorf("%v after the expiry: %q, want %q", late, got, Expired)
		}
	}
	if got := (Binding{Allowed: kinds}).denies(Result, expiry); got != Expired {
		t.Errorf("a binding without an expiry: %q, want %q", got, Expired)
	}
}

// TestSharedDefinitions holds the message schema's repeated definitions to the stored
// records' own.
func TestSharedDefinitions(t *testing.T) {
	defs := func(raw []byte, err error) map[string]any {
		var doc struct {
			Defs map[string]any `json:"$defs"`
		}
		if err != nil || json.Unmarshal(raw, &doc) != nil || len(doc.Defs) == 0 {
			t.Fatal("no definitions", err)
		}
		return doc.Defs
	}
	common := defs(os.ReadFile("../../internal/store/schemas/common.1.json"))
	common["id"] = common["typed"].(map[string]any)["properties"].(map[string]any)["id"]
	for name, def := range defs(worker.Files.ReadFile("message.1.json")) {
		if !reflect.DeepEqual(def, common[name]) {
			t.Errorf("%s is %v, but common.1.json has %v", name, def, common[name])
		}
	}
}
