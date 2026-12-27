//go:build ignore

// Damages one replica file of a run in s3-standin.go's store, for V10a: a file that a stock restore of position TXID
// reads. FILE is snapshot (the last file at or before TXID that holds the whole database from position 1 on), compacted (the
// file of levels 1 to 8 that follows that snapshot) or first (the first compaction's copy of the whole database). HOW is flip (one byte inverted in the middle of the file), value (one letter of stored prose changed, on a page
// that no later file replaces, and the file encoded again, so that its checksums hold) or find (no
// damage). Prints the key, or fails if there is no such file. Usage: go run damage.go STORE_DIR PREFIX TXID FILE HOW
package main

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/superfly/ltx"
)

type file struct {
	path, key string
	level     int // 9: a snapshot
	min, max  ltx.TXID
}

type page struct {
	ltx.PageHeader
	data []byte
}

func must[T any](v T, err error) T {
	if err != nil {
		log.Fatal(err)
	}
	return v
}

// files lists the run's replica files, whose keys end in LEVEL/MIN-MAX.ltx.
func files(dir, prefix string) (all []file) {
	for _, e := range must(os.ReadDir(dir)) {
		key := string(must(hex.DecodeString(e.Name())))
		f := file{path: filepath.Join(dir, e.Name()), key: key}
		if strings.HasPrefix(key, prefix) && strings.HasSuffix(key, ".ltx") {
			must(fmt.Sscanf(path.Base(path.Dir(key)), "%x", &f.level))
			f.min, f.max = must2(ltx.ParseFilename(path.Base(key)))
			all = append(all, f)
		}
	}
	return all
}

func must2(a, b ltx.TXID, err error) (ltx.TXID, ltx.TXID) { return must(a, err), b }

func pages(f file) (h ltx.Header, all []page) {
	d := ltx.NewDecoder(bytes.NewReader(must(os.ReadFile(f.path))))
	must(0, d.DecodeHeader())
	for {
		p := page{data: make([]byte, d.Header().PageSize)}
		if err := d.DecodePage(&p.PageHeader, p.data); err == io.EOF {
			return d.Header(), all
		} else {
			must(0, err)
		}
		all = append(all, p)
	}
}

func main() {
	dir, prefix, txid, what, how := os.Args[1], os.Args[2], must(ltx.ParseTXID(os.Args[3])), os.Args[4], os.Args[5]
	var snapshot, target file
	for _, f := range files(dir, prefix) {
		if f.min == 1 && f.max <= txid && (f.max > snapshot.max || f.max == snapshot.max && f.level > snapshot.level) {
			snapshot = f
		}
		if what == "first" && f.min == 1 && f.level == 1 {
			target = f
		}
	}
	for _, f := range files(dir, prefix) {
		if what == "compacted" && f.level > 0 && f.level < 9 && f.min <= snapshot.max+1 && f.max > max(snapshot.max, target.max) && f.max <= txid {
			target = f
		}
	}
	if what == "snapshot" {
		target = snapshot
	}
	body := must(os.ReadFile(target.path))
	switch how {
	case "find": // it only reads: an audit may be restoring this file
		fmt.Println(target.key)
		return
	case "flip":
		body[len(body)/2] ^= 0xff
	case "value":
		h, all := pages(target)
		later := map[uint32]bool{}
		for _, f := range files(dir, prefix) {
			if f.max > target.max {
				_, ps := pages(f)
				for _, p := range ps {
					later[p.Pgno] = true
				}
			}
		}
		text, done := regexp.MustCompile(`[a-z]{3,} [a-z]{3,} [a-z]{3,} [a-z]{3,}`), false
		var b bytes.Buffer
		e := must(ltx.NewEncoder(&b))
		must(0, e.EncodeHeader(h))
		for _, p := range all {
			if at := text.FindIndex(p.data); !done && at != nil && !later[p.Pgno] {
				p.data[at[0]], done = p.data[at[0]]^3, true
				log.Printf("page %d: %s", p.Pgno, p.data[max(0, at[0]-40):min(len(p.data), at[1]+40)])
			}
			must(0, e.EncodePage(ltx.PageHeader{Pgno: p.Pgno}, p.data))
		}
		if !done {
			log.Fatal("no stored text to change")
		}
		must(0, e.Close())
		body = b.Bytes()
	}
	must(0, os.WriteFile(target.path, body, 0o600))
	fmt.Println(target.key)
}
