package publication

import (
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
