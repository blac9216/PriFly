// Package replicatest makes replica files for tests, as Litestream would.
package replicatest

import (
	"bytes"
	"errors"
	"fmt"

	"github.com/superfly/ltx"
)

const pageSize = 4096

// Name is the name of the file for one position, below the replica's prefix.
func Name(at uint64) string { return fmt.Sprintf("0000/%016x-%016x.ltx", at, at) }

// File is the file for one position, with the pages of the database next that are not in prev.
func File(at uint64, prev, next []byte) []byte {
	return Encode(ltx.Header{PageSize: pageSize, MinTXID: ltx.TXID(at), MaxTXID: ltx.TXID(at)}, prev, next)
}

// Encode is a file with the positions and the page size that h gives.
func Encode(h ltx.Header, prev, next []byte) []byte {
	var b bytes.Buffer
	size := int(h.PageSize)
	h.Version, h.Flags, h.Commit = ltx.Version, ltx.HeaderFlagNoChecksum, uint32(len(next)/size)
	e, _ := ltx.NewEncoder(&b)
	err := e.EncodeHeader(h)
	for i := 0; err == nil && i < len(next); i += size {
		if page := next[i : i+size]; i+size > len(prev) || !bytes.Equal(page, prev[i:i+size]) {
			err = e.EncodePage(ltx.PageHeader{Pgno: uint32(i/size + 1)}, page)
		}
	}
	if err := errors.Join(err, e.Close()); err != nil {
		panic(err)
	}
	return b.Bytes()
}
