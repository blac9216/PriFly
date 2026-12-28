//go:build ignore

// Local S3-compatible stand-in for the Q13 probe's proof: the object subset the probe's gateway forwards
// (PUT with If-None-Match/If-Match, GET with Range, HEAD, ListObjectsV2), one bucket, objects as files.
// It is not R2, and a run against it is never a Q13 PASS. It checks every request's SigV4 header signature
// and payload hash with its own reading of the canonical request, and refuses one that does not verify. It
// logs one line per request it served ("METHOD KEY STATUS BODY_BYTES", a listing's prefix as its KEY), so a proof can compare what arrived
// with what the probe reported (accounted.sh). A request cut off in its body gets status 499 and the size it declared.
// Usage: go run s3-standin.go PORTFILE ROOT KEY_ID SECRET BUCKET
package main

import (
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
)

var (
	keyID, secret, bucket, objDir string
	mu                            sync.Mutex
	logf                          *os.File
	matched                       = map[string]int64{}
)

func main() {
	if len(os.Args) != 6 {
		log.Fatal("usage: s3-standin PORTFILE ROOT KEY_ID SECRET BUCKET")
	}
	keyID, secret, bucket = os.Args[3], os.Args[4], os.Args[5]
	objDir = filepath.Join(os.Args[2], "objects")
	if err := os.MkdirAll(objDir, 0o700); err != nil {
		log.Fatal(err)
	}
	var err error
	if logf, err = os.OpenFile(filepath.Join(os.Args[2], "requests.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err != nil {
		log.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(os.Args[1], []byte(strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)), 0o600); err != nil {
		log.Fatal(err)
	}
	log.Fatal(http.Serve(ln, http.HandlerFunc(handle)))
}

func enc(s string, path bool) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || strings.IndexByte("-_.~", c) >= 0 || path && c == '/' {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

func mac(k []byte, s string) []byte {
	m := hmac.New(sha256.New, k)
	m.Write([]byte(s))
	return m.Sum(nil)
}

// verify recomputes the request's SigV4 signature from what arrived on the wire.
func verify(r *http.Request, body []byte) string {
	auth := r.Header.Get("Authorization")
	const alg = "AWS4-HMAC-SHA256 "
	if !strings.HasPrefix(auth, alg) {
		return "no SigV4 Authorization"
	}
	f := map[string]string{}
	for _, part := range strings.Split(auth[len(alg):], ", ") {
		k, v, _ := strings.Cut(part, "=")
		f[k] = v
	}
	cred := strings.Split(f["Credential"], "/")
	date := r.Header.Get("X-Amz-Date")
	if len(cred) != 5 || cred[0] != keyID || cred[3] != "s3" || cred[4] != "aws4_request" || len(date) != 16 || cred[1] != date[:8] {
		return "credential scope"
	}
	sum := sha256.Sum256(body)
	if r.Header.Get("X-Amz-Content-Sha256") != hex.EncodeToString(sum[:]) {
		return "payload hash"
	}
	signed := strings.Split(f["SignedHeaders"], ";")
	if !sort.StringsAreSorted(signed) {
		return "signed headers unsorted"
	}
	var canon strings.Builder
	for _, h := range signed {
		v := r.Header.Values(h)
		if h == "host" {
			v = []string{r.Host}
		}
		if len(v) == 0 {
			return "signed header " + h + " missing"
		}
		canon.WriteString(h + ":" + strings.Join(strings.Fields(strings.Join(v, ",")), " ") + "\n")
	}
	for _, h := range []string{"host", "x-amz-date", "x-amz-content-sha256"} {
		if sort.SearchStrings(signed, h) == len(signed) || signed[sort.SearchStrings(signed, h)] != h {
			return h + " unsigned"
		}
	}
	var q []string
	for k, vs := range r.URL.Query() {
		for _, v := range vs {
			q = append(q, enc(k, false)+"="+enc(v, false))
		}
	}
	sort.Strings(q)
	if strings.Join(q, "&") != r.URL.RawQuery {
		return "query is not in canonical form"
	}
	creq := strings.Join([]string{r.Method, enc(r.URL.Path, true), r.URL.RawQuery, canon.String(), f["SignedHeaders"], hex.EncodeToString(sum[:])}, "\n")
	h := sha256.Sum256([]byte(creq))
	sts := "AWS4-HMAC-SHA256\n" + date + "\n" + strings.Join(cred[1:], "/") + "\n" + hex.EncodeToString(h[:])
	k := mac([]byte("AWS4"+secret), cred[1])
	k = mac(mac(mac(k, cred[2]), "s3"), "aws4_request")
	if hex.EncodeToString(mac(k, sts)) != f["Signature"] {
		return "signature"
	}
	return ""
}

func file(key string) string { return filepath.Join(objDir, hex.EncodeToString([]byte(key))) }

func etagOf(b []byte) string { s := md5.Sum(b); return `"` + hex.EncodeToString(s[:]) + `"` }

func fail(w http.ResponseWriter, status int, code string) {
	w.WriteHeader(status)
	fmt.Fprintf(w, "<?xml version=\"1.0\" encoding=\"UTF-8\"?><Error><Code>%s</Code></Error>", code)
}

// fails reads the file fail-every, whose lines are "N REGEXP". Of the requests ("METHOD KEY[?QUERY]") under one run's prefix
// that match a line, the first and then every Nth is a temporary failure: 2 not applied and 1 applied, in turn; else 0.
func fails(request, key string) int64 {
	b, _ := os.ReadFile(filepath.Join(filepath.Dir(objDir), "fail-every"))
	mu.Lock()
	defer mu.Unlock()
	for line := range strings.Lines(string(b)) {
		spec, match, _ := strings.Cut(strings.TrimSpace(line), " ")
		if every, _ := strconv.ParseInt(spec, 10, 64); every > 0 && regexp.MustCompile(match).MatchString(request) {
			id := line + strings.Join(strings.SplitN(key, "/", 3)[:min(2, strings.Count(key, "/"))], "/")
			n := matched[id]
			matched[id] = n + 1
			if n%every == 0 {
				return 2 - n/every%2
			}
		}
	}
	return 0
}

func handle(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	size := int64(len(body))
	key, _ := strings.CutPrefix(r.URL.Path, "/"+bucket)
	key = strings.TrimPrefix(key, "/")
	status, failure := http.StatusServiceUnavailable, int64(0)
	if err == nil {
		failure = fails(strings.TrimSuffix(r.Method+" "+key+"?"+r.URL.RawQuery, "?"), key)
	}
	switch {
	case err != nil: // the client went before its whole body was here
		status, size = 499, r.ContentLength
	case failure == 0:
		status = serve(w, r, key, body)
	case failure == 1:
		serve(httptest.NewRecorder(), r, key, body)
		fallthrough
	default:
		fail(w, status, "ServiceUnavailable")
	}
	logged := key
	if key == "" { // a listing logs the prefix it listed
		logged = r.URL.Query().Get("prefix")
	}
	mu.Lock()
	fmt.Fprintf(logf, "%s %s %d %d\n", r.Method, enc(logged, true), status, size)
	mu.Unlock()
}

func serve(w http.ResponseWriter, r *http.Request, key string, body []byte) int {
	if why := verify(r, body); why != "" {
		log.Printf("refused %s %s: %s", r.Method, r.URL, why)
		fail(w, http.StatusForbidden, "SignatureDoesNotMatch")
		return http.StatusForbidden
	}
	if !strings.HasPrefix(r.URL.Path, "/"+bucket) {
		fail(w, http.StatusNotFound, "NoSuchBucket")
		return http.StatusNotFound
	}
	if key == "" {
		if r.Method != http.MethodGet || r.URL.Query().Get("list-type") != "2" {
			fail(w, http.StatusNotImplemented, "NotImplemented")
			return http.StatusNotImplemented
		}
		mu.Lock()
		defer mu.Unlock()
		return list(w, r)
	}
	mu.Lock() // held across a PUT's precondition and write, released before any body is sent
	cur, err := os.ReadFile(file(key))
	exists := err == nil
	if r.Method != http.MethodPut {
		mu.Unlock()
	}
	switch r.Method {
	case http.MethodPut:
		defer mu.Unlock()
		im, inm := r.Header.Get("If-Match"), r.Header.Get("If-None-Match")
		if inm == "*" && exists || im != "" && (!exists || im != etagOf(cur)) {
			fail(w, http.StatusPreconditionFailed, "PreconditionFailed")
			return http.StatusPreconditionFailed
		}
		if err := os.WriteFile(file(key), body, 0o600); err != nil {
			fail(w, http.StatusInternalServerError, "InternalError")
			return http.StatusInternalServerError
		}
		w.Header().Set("ETag", etagOf(body))
		return http.StatusOK
	case http.MethodGet, http.MethodHead:
		if !exists {
			fail(w, http.StatusNotFound, "NoSuchKey")
			return http.StatusNotFound
		}
		w.Header().Set("ETag", etagOf(cur))
		w.Header().Set("Last-Modified", "Mon, 01 Jan 2024 00:00:00 GMT")
		status, part := http.StatusOK, cur
		if rg := r.Header.Get("Range"); rg != "" {
			a, b, ok := rangeOf(rg, int64(len(cur)))
			if !ok {
				fail(w, http.StatusRequestedRangeNotSatisfiable, "InvalidRange")
				return http.StatusRequestedRangeNotSatisfiable
			}
			part, status = cur[a:b+1], http.StatusPartialContent
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", a, b, len(cur)))
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(part)))
		w.WriteHeader(status)
		if r.Method == http.MethodGet {
			_, _ = w.Write(part)
		}
		return status
	}
	fail(w, http.StatusNotImplemented, "NotImplemented")
	return http.StatusNotImplemented
}

func rangeOf(h string, n int64) (int64, int64, bool) {
	spec, ok := strings.CutPrefix(h, "bytes=")
	a, b, ok2 := strings.Cut(spec, "-")
	if !ok || !ok2 || n == 0 {
		return 0, 0, false
	}
	if a == "" {
		k, err := strconv.ParseInt(b, 10, 64)
		return max(n-k, 0), n - 1, err == nil && k > 0
	}
	x, err := strconv.ParseInt(a, 10, 64)
	y := n - 1
	if b != "" {
		y2, err2 := strconv.ParseInt(b, 10, 64)
		if err2 != nil {
			return 0, 0, false
		}
		y = min(y2, n-1)
	}
	return x, y, err == nil && x <= y
}

type content struct {
	Key          string
	Size         int
	ETag         string
	LastModified string
}

func list(w http.ResponseWriter, r *http.Request) int {
	q := r.URL.Query()
	prefix, delim, after := q.Get("prefix"), q.Get("delimiter"), q.Get("start-after")
	if t := q.Get("continuation-token"); t != "" {
		after = t
	}
	maxKeys := 1000
	if m, err := strconv.Atoi(q.Get("max-keys")); err == nil && m >= 0 && m < 1000 {
		maxKeys = m
	}
	ents, _ := os.ReadDir(objDir)
	var keys []string
	for _, e := range ents {
		k, err := hex.DecodeString(e.Name())
		if err == nil && strings.HasPrefix(string(k), prefix) && string(k) > after {
			keys = append(keys, string(k))
		}
	}
	sort.Strings(keys)
	type cp struct{ Prefix string }
	var out struct {
		XMLName               xml.Name `xml:"ListBucketResult"`
		Name, Prefix          string
		KeyCount, MaxKeys     int
		IsTruncated           bool
		NextContinuationToken string `xml:",omitempty"`
		Contents              []content
		CommonPrefixes        []cp
	}
	out.Name, out.Prefix, out.MaxKeys = bucket, prefix, maxKeys
	seen := map[string]bool{}
	for _, k := range keys {
		if out.KeyCount == maxKeys {
			out.IsTruncated = true
			break
		}
		if delim != "" {
			if i := strings.Index(k[len(prefix):], delim); i >= 0 {
				p := k[:len(prefix)+i+len(delim)]
				if !seen[p] {
					seen[p] = true
					out.CommonPrefixes = append(out.CommonPrefixes, cp{p})
					out.KeyCount++
				}
				out.NextContinuationToken = k
				continue
			}
		}
		b, _ := os.ReadFile(file(k))
		out.Contents = append(out.Contents, content{k, len(b), etagOf(b), "2024-01-01T00:00:00.000Z"})
		out.KeyCount++
		out.NextContinuationToken = k
	}
	if !out.IsTruncated {
		out.NextContinuationToken = ""
	}
	w.Header().Set("Content-Type", "application/xml")
	b, _ := xml.Marshal(out)
	_, _ = w.Write(append([]byte(xml.Header), b...))
	return http.StatusOK
}
