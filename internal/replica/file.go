package replica

import (
	"bytes"
	"io"

	"github.com/superfly/ltx"
)

const pageSize = 4096

// file is a replica file: the pages that changed at a position.
type file struct {
	ltx.Header
	pages map[uint32][]byte
}

// decode reads a file to its end, where Close checks its page index and its checksum.
func decode(b []byte) (*file, error) {
	d := ltx.NewDecoder(bytes.NewReader(b))
	if err := d.DecodeHeader(); err != nil {
		return nil, err
	}
	f := &file{d.Header(), map[uint32][]byte{}}
	for {
		var h ltx.PageHeader
		page := make([]byte, f.PageSize)
		if err := d.DecodePage(&h, page); err == io.EOF {
			return f, d.Close()
		} else if err != nil {
			return nil, err
		}
		f.pages[h.Pgno] = page
	}
}
