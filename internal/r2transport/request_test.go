package r2transport

import (
	"errors"
	"net/http"
	"net/url"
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
		"get":            {Method: "GET", Key: "a/x", Query: query("x-id=GetObject"), Header: headers("Range", "bytes=2-3", "Accept", "x")},
		"head":           {Method: "HEAD", Key: "a/x"},
		"list":           {Method: "GET", Query: query("list-type=2&prefix=a/1&continuation-token=b&max-keys=5")},
		"put":            {Method: "PUT", Key: "a/x..y", Header: headers("If-None-Match", "*", "X-Amz-Date", "x")},
		"a whole object": {Method: "PUT", Key: "a/x", Body: make([]byte, Largest)},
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
		"delete":                   {Method: "DELETE", Key: "a/x"},
		"post":                     {Method: "POST", Key: "a/x"},
		"a part":                   {Method: "PUT", Key: "a/x", Query: query("partNumber=1&uploadId=2")},
		"another operation's name": {Method: "PUT", Key: "a/x", Query: query("x-id=UploadPart")},
		"a version":                {Method: "GET", Key: "a/x", Query: query("versionId=GetObject")},
		"a copy":                   {Method: "PUT", Key: "a/x", Header: headers("X-Amz-Copy-Source", "/b/a/x")},
		"its own token":            {Method: "GET", Key: "a/x", Header: headers("X-Amz-Security-Token", "T")},
		"an unknown condition":     {Method: "GET", Key: "a/x", Header: headers("If-Modified-Since", "x")},
		"a header twice":           {Method: "GET", Key: "a/x", Header: http.Header{"Range": {"bytes=0-1", "bytes=2-3"}}},
		"another prefix":           {Method: "GET", Key: "db/1/x"},
		"a dot":                    {Method: "GET", Key: "a/./x"},
		"up and out":               {Method: "GET", Key: "a/../db/1/x"},
		"the bucket":               {Method: "GET", Query: query("list-type=2")},
		"list another prefix":      {Method: "GET", Query: query("list-type=2&prefix=db/")},
		"list two prefixes":        {Method: "GET", Query: query("list-type=2&prefix=a/&prefix=")},
		"list the old way":         {Method: "GET", Query: query("prefix=a/")},
		"the bucket's settings":    {Method: "GET", Query: query("list-type=2&prefix=a/&versioning=")},
		"make a bucket":            {Method: "PUT", Query: query("list-type=2&prefix=a/")},
		"a read with a body":       {Method: "GET", Key: "a/x", Body: []byte("x")},
		"one byte too many":        {Method: "PUT", Key: "a/x", Body: make([]byte, Largest+1)},
	} {
		if err := allowed(clients, "factory", r); !errors.Is(err, ErrNotAllowed) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
