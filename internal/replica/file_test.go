package replica

import (
	"bytes"
	"reflect"
	"testing"

	"github.com/blac9216/PriFly/internal/replica/replicatest"
)

func TestAFileIsReadToItsEndOrNotAtAll(t *testing.T) {
	prev := bytes.Repeat([]byte("abcd"), 3*1024)
	next := append(bytes.Clone(prev), bytes.Repeat([]byte("e"), 4096)...)
	next[5000] = 'x'
	good := replicatest.File(7, prev, next)
	f, err := decode(good)
	if err != nil || f.MinTXID != 7 || f.MaxTXID != 7 || f.Commit != 4 || f.PageSize != pageSize || len(f.pages) != 2 || !bytes.Equal(f.pages[2], next[4096:8192]) || !bytes.Equal(f.pages[4], next[12288:]) {
		t.Fatalf("%+v, %v", f, err)
	}
	for i := range good { // but one that changes nothing that is read, as in the index of pages
		bad := bytes.Clone(good)
		bad[i] ^= 1
		if got, err := decode(bad); err == nil && !reflect.DeepEqual(got, f) {
			t.Errorf("byte %d of %d was changed", i, len(good))
		}
		if _, err := decode(good[:i]); err == nil {
			t.Errorf("cut to %d bytes of %d", i, len(good))
		}
	}
}
