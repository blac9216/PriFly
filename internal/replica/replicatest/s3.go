package replicatest

import (
	"crypto/md5"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

func tag(object []byte) string { return fmt.Sprintf("%q", fmt.Sprintf("%x", md5.Sum(object))) }

// S3 is a stand-in for the storage: one bucket, b, that can be read, written and listed.
type S3 struct {
	sync.Mutex
	Objects map[string][]byte
	Answer  func(r *http.Request) int // a status in place of the answer, unless it is 0. A write is still stored if it is above 1000
	Seen    []string
	Page    int // objects in one page of a list
}

func (s *S3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		panic(http.ErrAbortHandler) // an upload that breaks off stores nothing and gets no answer, as at the real storage
	}
	s.Lock()
	unlock := sync.OnceFunc(s.Unlock)
	defer unlock()
	key, q := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/b"), "/"), r.URL.Query()
	s.Seen = append(s.Seen, r.Method+" "+key)
	status := 0
	if s.Answer != nil {
		status = s.Answer(r)
	}
	object, there := s.Objects[key]
	if on := r.Header.Get("If-Match"); status == 0 && (on != "" && on != tag(object) || r.Header.Get("If-None-Match") == "*" && there) {
		status = 412
	}
	if r.Method == "PUT" && (status == 0 || status > 1000) {
		s.Objects[key], object = body, body
	}
	w.Header().Set("Etag", tag(object))
	switch {
	case status != 0:
		w.WriteHeader(status % 1000)
	case r.Method == "PUT":
	case key == "":
		var keys []string
		for k := range s.Objects {
			if strings.HasPrefix(k, q.Get("prefix")) && k > q.Get("start-after") && k > q.Get("continuation-token") {
				keys = append(keys, k)
			}
		}
		slices.Sort(keys)
		more := len(keys) > s.Page
		keys = keys[:min(s.Page, len(keys))]
		fmt.Fprintf(w, "<ListBucketResult><IsTruncated>%t</IsTruncated>", more)
		if more {
			fmt.Fprintf(w, "<NextContinuationToken>%s</NextContinuationToken>", keys[len(keys)-1])
		}
		for _, k := range keys {
			fmt.Fprintf(w, "<Contents><Key>%s</Key><Size>%d</Size><LastModified>2026-12-28T00:00:00Z</LastModified></Contents>", k, len(s.Objects[k]))
		}
		io.WriteString(w, "</ListBucketResult>")
	case !there:
		w.WriteHeader(404)
		io.WriteString(w, "<Error><Code>NoSuchKey</Code></Error>")
	default:
		unlock() // a client that reads several files at once may take this one last
		http.ServeContent(w, r, "", time.Unix(1, 0), strings.NewReader(string(object)))
	}
}
