package r2transport

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Secret holds a text that never prints: fmt shows the pointer, also inside a struct whose fields are not exported, where
// it would not ask a String method.
type Secret struct{ text *string }

// Hide returns s as a Secret.
func Hide(s string) Secret { return Secret{&s} }

func (s Secret) show() string {
	if s.text == nil {
		return ""
	}
	return *s.text
}

// Key signs requests with AWS Signature Version 4 for S3. Token is the session token of a temporary key, or empty.
type Key struct{ ID, Secret, Token Secret }

const (
	stamp   = "20060102T150405Z"
	maxSkew = 15 * time.Minute
)

func hexSum(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

func mac(key []byte, s string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(s))
	return m.Sum(nil)
}

// canonicalQuery is q as Amazon's rules write it, for every query that allowed lets through. For others the order can
// differ: Amazon sorts names after encoding them, not before, and also sorts the values of a name that comes twice.
func canonicalQuery(q url.Values) string { return strings.ReplaceAll(q.Encode(), "+", "%20") }

// canonicalPath is the path p as Amazon's rules write it.
func canonicalPath(p string) string {
	return strings.NewReplacer("+", "%20", "%2F", "/").Replace(url.QueryEscape(p))
}

// signature is that of a request with these signed headers, named in lower case and sorted, at the time in when.
func signature(method, path, query string, signed []string, value func(string) string, body, when, region string, secret Secret) string {
	var c strings.Builder
	c.WriteString(method + "\n" + path + "\n" + query + "\n")
	for _, h := range signed {
		c.WriteString(h + ":" + strings.Join(strings.Fields(value(h)), " ") + "\n")
	}
	c.WriteString("\n" + strings.Join(signed, ";") + "\n" + body)
	day := when[:8]
	k := mac(mac(mac(mac([]byte("AWS4"+secret.show()), day), region), "s3"), "aws4_request")
	return hex.EncodeToString(mac(k, "AWS4-HMAC-SHA256\n"+when+"\n"+day+"/"+region+"/s3/aws4_request\n"+hexSum([]byte(c.String()))))
}

// sign signs r, which is not signed yet and whose URL has its path and query in canonical form, with all of its headers.
func sign(r *http.Request, body string, k Key, region string, now time.Time) {
	when := now.UTC().Format(stamp)
	r.Header.Set("X-Amz-Date", when)
	r.Header.Set("X-Amz-Content-Sha256", body)
	if token := k.Token.show(); token != "" {
		r.Header.Set("X-Amz-Security-Token", token)
	}
	signed := []string{"host"}
	for h := range r.Header {
		signed = append(signed, strings.ToLower(h))
	}
	slices.Sort(signed)
	s := signature(r.Method, r.URL.EscapedPath(), r.URL.RawQuery, signed, headerOf(r, r.URL.Host), body, when, region, k.Secret)
	r.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+k.ID.show()+"/"+when[:8]+"/"+region+"/s3/aws4_request, SignedHeaders="+strings.Join(signed, ";")+", Signature="+s)
}

func headerOf(r *http.Request, host string) func(string) string {
	return func(h string) string {
		if h == "host" {
			return host
		}
		return strings.Join(r.Header.Values(h), ",")
	}
}

var (
	authorization = regexp.MustCompile(`^AWS4-HMAC-SHA256 Credential=([^/, ]+)/[0-9]{8}/[^/, ]+/s3/aws4_request, ?SignedHeaders=([a-z0-9;-]+), ?Signature=([0-9a-f]{64})$`)
	errWho        = errors.New("the request is not signed by a known client")
)

// authenticate returns the name of the client that signed r, and the digest that it signed for the body, which is not
// compared with the body here. query is that of r. The host, each header that is passed on and each of Amazon's own must be
// signed. The day and the region that the client names are not looked at, because the signature is worked out with the
// real ones.
func authenticate(r *http.Request, query url.Values, clients map[string]Client, region string, now time.Time) (name, body string, err error) {
	m := authorization.FindStringSubmatch(r.Header.Get("Authorization"))
	if m == nil || len(r.Header.Values("Authorization")) != 1 {
		return "", "", errWho
	}
	when, body, signed := r.Header.Get("X-Amz-Date"), r.Header.Get("X-Amz-Content-Sha256"), strings.Split(m[2], ";")
	at, err := time.Parse(stamp, when)
	if err != nil || now.Sub(at).Abs() > maxSkew || !slices.Contains(signed, "host") {
		return "", "", errWho
	}
	for h := range r.Header {
		if (strings.HasPrefix(h, "X-Amz-") || slices.Contains(passed, h)) && !slices.Contains(signed, strings.ToLower(h)) {
			return "", "", errWho
		}
	}
	client, known := clients[m[1]]
	want := signature(r.Method, r.URL.EscapedPath(), canonicalQuery(query), signed, headerOf(r, r.Host), body, when, region, client.Secret)
	if !hmac.Equal([]byte(want), []byte(m[3])) || !known || client.Secret.show() == "" {
		return "", "", errWho
	}
	return m[1], body, nil
}
