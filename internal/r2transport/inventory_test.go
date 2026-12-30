package r2transport

import (
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestAnInventoryIsWholeOrNothing(t *testing.T) {
	const object = "<Contents><Key>a/x</Key><Size>%d</Size></Contents>"
	page := func(rest string, sizes ...int) string {
		s := `<?xml version="1.0" encoding="UTF-8"?><ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Name>b</Name>`
		for _, n := range sizes {
			s += fmt.Sprintf(object, n)
		}
		return s + rest + "</ListBucketResult>"
	}
	last, more := "<IsTruncated>false</IsTruncated>", "<IsTruncated>true</IsTruncated><NextContinuationToken>n+/2</NextContinuationToken>"
	for name, c := range map[string]struct {
		first, second string
		status        int // of the second
		want          int64
	}{
		"nothing stored":               {page(last), "", 200, 0},
		"one page":                     {page(last, 3, 4), "", 200, 7},
		"two pages":                    {page(more, 3, 4), page(last, 5), 200, 12},
		"second page fails":            {page(more, 3), page(last, 5), 503, -1},
		"a part of a page":             {page(more, 3), page(last, 5), 206, -1},
		"more, unnamed":                {page(more, 3), page("<IsTruncated>true</IsTruncated>", 5), 200, -1},
		"a broken answer":              {page(last, 3), "", 200, -1},
		"always more":                  {page(more, 3), page(more, 5), 200, -1},
		"no token":                     {page("<IsTruncated>true</IsTruncated>", 3), "", 200, -1},
		"cut short":                    {strings.TrimSuffix(page(last, 3), "</ListBucketResult>"), "", 200, -1},
		"no end stated":                {page("", 3), "", 200, -1},
		"no size":                      {page("<Contents><Key>a/y</Key></Contents>"+last, 3), "", 200, -1},
		"an empty size":                {page("<Contents><Key>a/y</Key><Size></Size></Contents>"+last, 3), "", 200, -1},
		"an empty end":                 {page("<IsTruncated/>", 3), "", 200, -1},
		"an empty end, and more named": {page("<IsTruncated></IsTruncated><NextContinuationToken>n</NextContinuationToken>", 3), "", 200, -1},
		"no name":                      {page("<Contents><Size>1</Size></Contents>"+last, 3), "", 200, -1},
		"another folder's":             {page("<Contents><Key>b/a/x</Key><Size>1</Size></Contents>"+last, 3), "", 200, -1},
		"a size below zero":            {page(last, 3, -1), "", 200, -1},
		"an endless sum":               {page(last, math.MaxInt64, 1), "", 200, -1},
		"another answer":               {"<Error><IsTruncated>false</IsTruncated></Error>", "", 200, -1},
	} {
		var asked []url.Values
		back := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			asked = append(asked, r.URL.Query())
			if name == "a broken answer" {
				w.Header().Set("Content-Length", "9999") // and the connection ends before that
			}
			if len(asked) == 1 {
				io.WriteString(w, c.first)
				return
			}
			w.WriteHeader(c.status)
			io.WriteString(w, c.second)
		}))
		at, _ := url.Parse(back.URL)
		charged := 0
		tr := New(Transport{Storage: at, Bucket: "b", Region: "auto", Clients: map[string]Client{"factory": {Prefix: "a/"}},
			Charge: func(string, Request) (func(Record), error) { charged++; return func(Record) {}, nil }, Done: func(Record) {}}, &http.Transport{})
		sum, err := tr.Stored(t.Context(), "factory", "a/")
		if c.want < 0 && (!errors.Is(err, ErrNoInventory) || sum != 0) || c.want >= 0 && (err != nil || sum != c.want) || charged != len(asked) {
			t.Errorf("%s: %d, %v, %d charged for %d", name, sum, err, charged, len(asked))
		}
		if name == "more, unnamed" && len(asked) != 2 {
			t.Errorf("%s: asked %d times", name, len(asked))
		}
		if asked[0].Get("prefix") != "a/" || c.second != "" && (len(asked) < 2 || asked[1].Get("continuation-token") != "n+/2" || asked[1].Get("prefix") != "a/") {
			t.Errorf("%s: asked %v", name, asked)
		}
		asked = nil
		n, bytes := 0, int64(0)
		err = tr.List(t.Context(), "factory", "a/", func(key string, size int64) error {
			if n, bytes = n+1, bytes+size; key != "a/x" {
				t.Errorf("%s: listed %q", name, key)
			}
			return nil
		})
		if all := strings.Count(c.first+c.second, "<Key>"); name != "an endless sum" && ((err == nil) != (c.want >= 0) || err != nil && !errors.Is(err, ErrNoInventory) || err == nil && (n != all || bytes != c.want)) {
			t.Errorf("%s: %d objects of %d bytes, %v", name, n, bytes, err)
		}
		asked = nil
		if err := tr.List(t.Context(), "factory", "a/", func(string, int64) error { return io.EOF }); n > 0 && err != io.EOF {
			t.Errorf("%s: a refused object: %v", name, err)
		}
		asked, charged = nil, 0
		if _, err := tr.Stored(t.Context(), "factory", "other/"); !errors.Is(err, ErrNoInventory) || charged != len(asked) {
			t.Errorf("%s: another client's objects: %v", name, err)
		}
		back.Close()
	}
}

func TestAnEndlessInventoryUsesItsRoom(t *testing.T) {
	asked := 0
	back := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++ // two pages that name each other
		fmt.Fprintf(w, "<ListBucketResult><Contents><Key>a/x</Key><Size>1</Size></Contents><IsTruncated>true</IsTruncated><NextContinuationToken>%d</NextContinuationToken></ListBucketResult>", asked%2)
	}))
	defer back.Close()
	at, _ := url.Parse(back.URL)
	full, left := errors.New("no room"), 7
	tr := New(Transport{Storage: at, Bucket: "b", Region: "auto", Clients: map[string]Client{"factory": {Prefix: "a/"}},
		Charge: func(string, Request) (func(Record), error) {
			if left--; left < 0 {
				return nil, full
			}
			return func(Record) {}, nil
		}, Done: func(Record) {}}, &http.Transport{})
	if sum, err := tr.Stored(t.Context(), "factory", "a/"); !errors.Is(err, ErrNoInventory) || !errors.Is(err, full) || sum != 0 || asked != 7 {
		t.Errorf("%d, %v after %d pages", sum, err, asked)
	}
}
