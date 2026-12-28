package r2transport

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// These are the examples of the Amazon S3 User Guide, "Signature Calculations for the Authorization Header", with the
// key pair and the signatures that it publishes, and one with a session token that botocore 1.44.23 signed.
func TestTheSignatureIsAmazons(t *testing.T) {
	amazon := Key{ID: Hide("AKIAIOSFODNN7EXAMPLE"), Secret: Hide("wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY")}
	then := time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		method, target, body, region string
		header                       map[string]string
		key                          Key
		at                           time.Time
		want                         string
	}{
		{"GET", "https://examplebucket.s3.amazonaws.com/test.txt", "", "us-east-1", map[string]string{"Range": "bytes=0-9"}, amazon, then, "f0e8bdb87c964420e857bd35b5d6ed310bd44f0170aba48dd91039c6036bdb41"},
		{"PUT", "https://examplebucket.s3.amazonaws.com/test%24file.text", "Welcome to Amazon S3.", "us-east-1", map[string]string{"Date": "Fri, 24 May 2013 00:00:00 GMT", "X-Amz-Storage-Class": "REDUCED_REDUNDANCY"}, amazon, then, "98ad721746da40c64f1a55b78f14c238d841ea1380cd77a1b5971af0ece108bd"},
		{"GET", "https://examplebucket.s3.amazonaws.com/?max-keys=2&prefix=J", "", "us-east-1", nil, amazon, then, "34b48302e7b5fa45bde8084f4b7868a86f0a534bc59db6670ed5711ef69dc6f7"},
		{"PUT", "https://acct.r2.cloudflarestorage.com/bucket/prifly-400-7/a.ltx?x-id=PutObject", "hello", "auto", nil, Key{Hide("KEYID"), Hide("SECRET"), Hide("FQoGZXIvYXdzEXAMPLETOKEN/+=")}, time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC), "bc432d92ea6e6bb64d4157f8452109fc35cc57360028c977dd193d8278a61b7a"},
	} {
		r, _ := http.NewRequest(c.method, c.target, nil)
		for h, v := range c.header {
			r.Header.Set(h, v)
		}
		sign(r, hexSum([]byte(c.body)), c.key, c.region, c.at)
		if got := r.Header.Get("Authorization"); !strings.HasSuffix(got, "Signature="+c.want) || !strings.Contains(got, "Credential="+c.key.ID.show()+"/") {
			t.Errorf("%s %s: %s", c.method, c.target, got)
		}
	}
	one, _ := http.NewRequest("GET", "http://x/", nil)
	two := one.Clone(t.Context())
	one.Header.Set("X", "a b")
	two.Header.Set("X", " a   b")
	sign(one, "", amazon, "r", then)
	sign(two, "", amazon, "r", then)
	if one.Header.Get("Authorization") != two.Header.Get("Authorization") {
		t.Error("spaces in a header change its signature")
	}
	if got := canonicalQuery(url.Values{"b": {"1"}, "a é": {"x+y/~*"}}); got != "a%20%C3%A9=x%2By%2F~%2A&b=1" {
		t.Errorf("the query is %s", got)
	}
}

func TestAKeyNeverPrints(t *testing.T) {
	key := Key{Hide("KEYID"), Hide("SECRET"), Hide("TOKEN")}
	holder, client := struct{ key Key }{key}, Client{key.Secret, "a/"}
	js, _ := json.Marshal([]any{key, client})
	got := string(js)
	for _, verb := range []string{"%v", "%#v", "%s", "%d"} {
		got += fmt.Sprintf(verb+verb+verb+verb, key, &key, holder, client)
	}
	if strings.Contains(got, "KEYID") || strings.Contains(got, "SECRET") || strings.Contains(got, "TOKEN") {
		t.Error(got)
	}
}

func TestOnlyAKnownClientsSignatureIsAccepted(t *testing.T) {
	now := time.Now()
	clients := map[string]Client{"litestream": {Hide("LSECRET"), "db/1/"}, "factory": {Prefix: "a/"}}
	set := func(h, v string) func(*http.Request) { return func(r *http.Request) { r.Header.Set(h, v) } }
	as := func(id, secret, region string, at time.Time) func(*http.Request) {
		return func(r *http.Request) {
			r.Header.Del("Authorization")
			sign(r, "sum", Key{ID: Hide(id), Secret: Hide(secret)}, region, at)
		}
	}
	for name, change := range map[string]func(*http.Request){
		"": func(*http.Request) {}, "one it need not sign": set("Accept", "x"), "a little early": as("litestream", "LSECRET", "auto", now.Add(14*time.Minute)),
		"a condition changed": set("If-Match", "z"), "another digest": set("X-Amz-Content-Sha256", "x"), "a later time": set("X-Amz-Date", now.Add(time.Minute).UTC().Format(stamp)),
		"a range added": set("Range", "bytes=0-1"),
		"a condition added to a write": func(r *http.Request) {
			r.Method = "PUT"
			r.Header.Del("If-Match")
			as("litestream", "LSECRET", "auto", now)(r)
			r.Header.Set("If-Match", "y")
		},
		"its own token, unsigned": set("X-Amz-Security-Token", "T"),
		"the host unsigned": func(r *http.Request) {
			signed := []string{"if-match", "x-amz-content-sha256", "x-amz-date"}
			s := signature("GET", "/b/x%20y", "a=1", signed, headerOf(r, ""), "sum", r.Header.Get("X-Amz-Date"), "auto", Hide("LSECRET"))
			set("Authorization", "AWS4-HMAC-SHA256 Credential=litestream/20261228/auto/s3/aws4_request, SignedHeaders="+strings.Join(signed, ";")+", Signature="+s)(r)
		},
		"only the signature's start": func(r *http.Request) {
			a := r.Header.Get("Authorization")
			r.Header.Set("Authorization", a[:len(a)-8]+"00000000")
		},
		"another query":      func(r *http.Request) { r.URL.RawQuery = "a=2" },
		"another path":       func(r *http.Request) { r.URL.Path = "/c" },
		"another method":     func(r *http.Request) { r.Method = "PUT" },
		"another host":       func(r *http.Request) { r.Host = "elsewhere" },
		"none":               func(r *http.Request) { r.Header.Del("Authorization") },
		"two":                func(r *http.Request) { r.Header.Add("Authorization", "x") },
		"a wrong secret":     as("litestream", "x", "auto", now),
		"an unknown client":  as("other", "", "auto", now),
		"one with no secret": as("factory", "", "auto", now),
		"another region":     as("litestream", "LSECRET", "us-east-1", now),
		"an early one":       as("litestream", "LSECRET", "auto", now.Add(16*time.Minute)),
		"an old one":         as("litestream", "LSECRET", "auto", now.Add(-16*time.Minute)),
	} {
		r, _ := http.NewRequest("GET", "http://door/b/x%20y?a=1", nil)
		r.Header.Set("If-Match", "y")
		as("litestream", "LSECRET", "auto", now)(r)
		change(r)
		client, sum, err := authenticate(r, r.URL.Query(), clients, "auto", now)
		if good := name == "" || strings.HasPrefix(name, "one it") || strings.HasPrefix(name, "a little"); good != (err == nil) || good && (client != "litestream" || sum != "sum") {
			t.Errorf("%q: %q %q, %v", name, client, sum, err)
		}
	}
}
