package release

import (
	"encoding/hex"
	"hash"
	"io"
)

// cutter passes on what is written, and cuts it into parts.
type cutter struct {
	w           io.Writer
	whole, part hash.Hash
	size        int64 // of the part so far
	a           Archive
}

func (c *cutter) cut() {
	if c.size > 0 {
		c.a.Parts = append(c.a.Parts, Part{hex.EncodeToString(c.part.Sum(nil)), c.size})
		c.a.Size += c.size
		c.size = 0
		c.part.Reset()
	}
}

func (c *cutter) Write(p []byte) (n int, err error) {
	for len(p) > 0 && err == nil {
		some := p[:min(int64(len(p)), PartSize-c.size)]
		var m int
		m, err = io.MultiWriter(c.whole, c.part, c.w).Write(some)
		n, c.size, p = n+m, c.size+int64(m), p[m:]
		if c.size == PartSize {
			c.cut()
		}
	}
	return n, err
}
