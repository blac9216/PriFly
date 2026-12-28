package r2transport

import (
	"errors"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"testing"
)

func query(s string) url.Values { q, _ := url.ParseQuery(s); return q }

func headers(pairs ...string) http.Header {
	h := http.Header{}
	for i := 0; i < len(pairs); i += 2 {
		h.Set(pairs[i], pairs[i+1])
	}
	return h
}

func TestOnlyTheListedRequestsAreAllowed(t *testing.T) {
	clients := map[string]Client{"factory": {Prefix: "a/"}, "nothing": {Secret: Hide("NSECRET")}}
	for name, r := range map[string]Request{
		"get":            {Method: "GET", Key: "a/x", Query: query("x-id=GetObject"), Header: headers("Range", "bytes=2-3", "Accept", "")},
		"head":           {Method: "HEAD", Key: "a/x"},
		"list":           {Method: "GET", Query: query("list-type=2&prefix=a/1&continuation-token=b&max-keys=5")},
		"put":            {Method: "PUT", Key: "a/x..y", Header: headers("If-None-Match", "*", "X-Amz-Date", "x", "X-Amz-Content-Sha256", "x", "X-Amz-Meta-Litestream-Timestamp", "7")},
		"a whole object": {Method: "PUT", Key: "a/x", Body: make([]byte, 128<<20)},
	} {
		if err := allowed(clients, "factory", r); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		for _, client := range []string{"nobody", "nothing"} {
			if err := allowed(clients, client, r); !errors.Is(err, ErrNotAllowed) {
				t.Errorf("%s, %s: %v", name, client, err)
			}
		}
	}
	for name, r := range map[string]Request{
		"delete":                      {Method: "DELETE", Key: "a/x"},
		"post":                        {Method: "POST", Key: "a/x"},
		"a part":                      {Method: "PUT", Key: "a/x", Query: query("partNumber=1&uploadId=2")},
		"another operation's name":    {Method: "PUT", Key: "a/x", Query: query("x-id=UploadPart")},
		"a version":                   {Method: "GET", Key: "a/x", Query: query("versionId=GetObject")},
		"a copy":                      {Method: "PUT", Key: "a/x", Header: headers("X-Amz-Copy-Source", "/b/a/x")},
		"its own token":               {Method: "GET", Key: "a/x", Header: headers("X-Amz-Security-Token", "T")},
		"an unknown condition":        {Method: "GET", Key: "a/x", Header: headers("If-Modified-Since", "x")},
		"a write's unknown condition": {Method: "PUT", Key: "a/x", Header: headers("If-Unmodified-Since", "x")},
		"a copy by hand":              {Method: "PUT", Key: "a/x", Header: http.Header{"x-amz-copy-source": {"/b/a/x"}}},
		"a range by hand":             {Method: "GET", Key: "a/x", Header: http.Header{"range": {"bytes=0-1"}}},
		"a blank condition":           {Method: "PUT", Key: "a/x", Header: headers("If-Match", "")},
		"a blank range":               {Method: "GET", Key: "a/x", Header: headers("Range", " ")},
		"a condition twice":           {Method: "PUT", Key: "a/x", Header: http.Header{"If-Match": {"x", "y"}}},
		"a condition without a value": {Method: "PUT", Key: "a/x", Header: http.Header{"If-Match": nil}},
		"a condition by hand":         {Method: "PUT", Key: "a/x", Header: http.Header{"if-match": {"x"}}},
		"a header twice":              {Method: "GET", Key: "a/x", Header: http.Header{"Range": {"bytes=0-1", "bytes=2-3"}}},
		"another prefix":              {Method: "GET", Key: "db/1/x"},
		"write to another prefix":     {Method: "PUT", Key: "db/a/x"},
		"look at another prefix":      {Method: "HEAD", Key: "db/a/x"},
		"a dot":                       {Method: "GET", Key: "a/./x"},
		"up and out":                  {Method: "GET", Key: "a/../db/1/x"},
		"write up and out":            {Method: "PUT", Key: "a/x/.."},
		"the bucket":                  {Method: "GET", Query: query("list-type=2")},
		"list another prefix":         {Method: "GET", Query: query("list-type=2&prefix=db/")},
		"list further down":           {Method: "GET", Query: query("list-type=2&prefix=db/a/")},
		"list two prefixes":           {Method: "GET", Query: query("list-type=2&prefix=a/&prefix=")},
		"list the old way":            {Method: "GET", Query: query("prefix=a/")},
		"the bucket's settings":       {Method: "GET", Query: query("list-type=2&prefix=a/&versioning=")},
		"make a bucket":               {Method: "PUT", Query: query("list-type=2&prefix=a/")},
		"a read with a body":          {Method: "GET", Key: "a/x", Body: []byte("x")},
		"a look with a body":          {Method: "HEAD", Key: "a/x", Body: []byte("x")},
		"one byte too many":           {Method: "PUT", Key: "a/x", Body: make([]byte, 128<<20+1)},
	} {
		if err := allowed(clients, "factory", r); !errors.Is(err, ErrNotAllowed) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestWhereAndHowARequestIsSent(t *testing.T) {
	base := url.URL{Scheme: "https", Host: "r2", Path: "/base/"}
	want := headers("Cache-Control", "", "Content-Disposition", "2", "Content-Encoding", "3", "Content-Md5", "4", "Content-Type", "5", "If-Match", "6", "If-None-Match", "7", "Range", "8", "X-Amz-Meta-Litestream-Timestamp", "9")
	given := want.Clone()
	maps.Copy(given, http.Header{"Accept": {"x"}, "X-Amz-Date": {"x"}, "Authorization": {"x"}, "x-amz-copy-source": {"x"}})
	put := Request{Method: "PUT", Key: "a/x é+*%2F", Body: []byte("abc"), Header: given}.at(base, "b")
	if put.Method != "PUT" || put.URL.String() != "https://r2/base/b/a/x%20%C3%A9%2B%2A%252F" || put.ContentLength != 3 || !maps.EqualFunc(put.Header, want, slices.Equal) {
		t.Errorf("%+v, %s", put, put.URL)
	}
	if list := (Request{Method: "GET", Query: query("prefix=a/&list-type=2")}).at(base, "b"); list.Method != "GET" || list.URL.String() != "https://r2/base/b?list-type=2&prefix=a%2F" || len(list.Header) != 0 {
		t.Errorf("%s %s, %v", list.Method, list.URL, list.Header)
	}
}
