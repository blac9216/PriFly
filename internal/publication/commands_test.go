package publication

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/blac9216/PriFly/internal/store"
)

func TestOnlyADeclaredTypeMayShare(t *testing.T) {
	for _, c := range []struct {
		needs, earlier []string
		shares         bool
	}{
		{nil, nil, false}, {nil, []string{"a"}, false}, {[]string{}, []string{"a"}, true},
		{[]string{"a"}, []string{"b"}, true}, {[]string{"a"}, []string{"b", "a"}, false}, {[]string{"a"}, []string{"a", "b"}, false},
		{[]string{"a", "b"}, []string{"b"}, false}, {[]string{"a", "b"}, []string{"a"}, false},
	} {
		if got := (Type{Needs: c.needs}).Shares(c.earlier...); got != c.shares {
			t.Errorf("needs %q after %q: %t", c.needs, c.earlier, got)
		}
	}
}

func TestAStoredResultAnswersItsOwnRequest(t *testing.T) {
	released := store.Stored{Sequence: 4, Result: []byte(`{"provenance":{"actor":{"id":"act_1"}},"request_digest":"aa","disposition":"RELEASED","released":{"changed":[{"kind":"project","id":"prj_1","revision":2}]}}`)}
	rejected := store.Stored{Sequence: 5, Result: []byte(`{"provenance":{"actor":{"id":"act_1"}},"request_digest":"bb","disposition":"REJECTED","rejected":{"reason":"STALE_REVISION","detail":"d","next_action":"refresh"}}`)}
	for _, c := range []struct {
		digest string
		stored store.Stored
		want   Answer
	}{
		{"aa", released, Answer{Command: "cmd_1", Disposition: Released, Changed: []store.Ref{{Kind: "project", ID: "prj_1", Revision: 2}}}},
		{"bb", rejected, Answer{Command: "cmd_1", Disposition: Rejected, Rejection: &store.Rejection{Reason: "STALE_REVISION", Detail: "d", NextAction: "refresh"}}},
	} {
		if got, err := published(store.Command{ID: "cmd_1", RequestDigest: c.digest, Actor: "act_1"}, c.stored); err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("answer %+v %v, want %+v", got, err, c.want)
		}
		for what, other := range map[string]store.Command{"bytes": {ID: "cmd_1", RequestDigest: "cc", Actor: "act_1"}, "sender": {ID: "cmd_1", RequestDigest: c.digest, Actor: "act_2"}} {
			if got, err := published(other, c.stored); !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), "cmd_1") || !reflect.DeepEqual(got, Answer{}) {
				t.Errorf("another %s: %+v %v", what, got, err)
			}
		}
	}
	if _, err := published(store.Command{ID: "cmd_1"}, store.Stored{Result: []byte("{")}); err == nil || errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), "cmd_1") {
		t.Errorf("a broken result: %v", err)
	}
}
