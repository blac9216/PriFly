package publication

import (
	"encoding/json"
	"errors"

	"github.com/blac9216/PriFly/internal/r2transport"
)

// standbyRoom is what a standby grant has: two of the largest tickets, and room to plan the restore and to claim it.
var standbyRoom = r2transport.Room{Bytes: 768 << 20, Writes: 3072, Requests: 24_576}

// StandbyGrant is the record of a grant for whoever starts next. The first is saved with a Factory's first ordinary grant.
func StandbyGrant(id string, generation int64, prefixes []string) map[string]any {
	var under []any
	for _, p := range prefixes {
		under = append(under, p)
	}
	return map[string]any{"kind": "storage_grant", "schema_version": 1, "id": id, "revision": 1, "generation": generation, "class": string(r2transport.Standby),
		"prefixes": under, "bytes": standbyRoom.Bytes, "writes": standbyRoom.Writes, "requests": standbyRoom.Requests, "seconds": 600}
}

// newest is the grant of a class that was saved last, or nil. Of open standby grants every older one was claimed, because a
// renewal issues none while one stands unclaimed.
func newest(open [][]byte, class r2transport.Class) (last *grant, err error) {
	at := int64(0)
	for _, b := range open {
		var of struct {
			Provenance struct {
				Sequence int64 `json:"application_sequence"`
			}
		}
		g := &grant{record: b}
		if err := errors.Join(json.Unmarshal(b, &g.Grant), json.Unmarshal(b, &of)); err != nil {
			return nil, err
		}
		if g.Grant.Class == class && of.Provenance.Sequence > at {
			last, at = g, of.Provenance.Sequence
		}
	}
	return last, nil
}
