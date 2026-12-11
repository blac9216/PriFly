package main

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// The three header-signed examples of the Amazon S3 API Reference, "Signature Calculations for the
// Authorization Header: Transferring Payload in a Single Chunk (AWS Signature Version 4)": the published key
// pair, date and signatures. They pin the signer against values it did not produce.
func TestSignV4PublishedExamples(t *testing.T) {
	when := time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name, method, path, query string
		headers                   map[string]string
		payload, signed, sig      string
	}{
		{"GET Object", "GET", "/test.txt", "", map[string]string{"Range": "bytes=0-9"}, emptySHA256,
			"host;range;x-amz-content-sha256;x-amz-date", "f0e8bdb87c964420e857bd35b5d6ed310bd44f0170aba48dd91039c6036bdb41"},
		{"PUT Object", "PUT", "/test$file.text", "", map[string]string{"Date": "Fri, 24 May 2013 00:00:00 GMT", "X-Amz-Storage-Class": "REDUCED_REDUNDANCY"},
			"44ce7dd67c959e0d3524ffac1771dfbba87d2b6b4b4e99e42034a8b803f8b072",
			"date;host;x-amz-content-sha256;x-amz-date;x-amz-storage-class", "98ad721746da40c64f1a55b78f14c238d841ea1380cd77a1b5971af0ece108bd"},
		{"GET Bucket (List Objects)", "GET", "/", "max-keys=2&prefix=J", nil, emptySHA256,
			"host;x-amz-content-sha256;x-amz-date", "34b48302e7b5fa45bde8084f4b7868a86f0a534bc59db6670ed5711ef69dc6f7"},
	} {
		t.Run(c.name, func(t *testing.T) {
			q, _ := url.ParseQuery(c.query)
			u := &url.URL{Scheme: "https", Host: "examplebucket.s3.amazonaws.com", Path: c.path, RawPath: uriEncode(c.path, true), RawQuery: canonicalQuery(q)}
			req := &http.Request{Method: c.method, URL: u, Header: http.Header{}}
			for k, v := range c.headers {
				req.Header.Set(k, v)
			}
			signV4(req, c.payload, "us-east-1", "AKIAIOSFODNN7EXAMPLE", "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY", when)
			want := "AWS4-HMAC-SHA256 Credential=AKIAIOSFODNN7EXAMPLE/20130524/us-east-1/s3/aws4_request, SignedHeaders=" + c.signed + ", Signature=" + c.sig
			if got := req.Header.Get("Authorization"); got != want {
				t.Fatalf("Authorization\n got %s\nwant %s", got, want)
			}
		})
	}
}

func TestURIEncode(t *testing.T) {
	for in, want := range map[string]string{"a b": "a%20b", "~-_.": "~-_.", "a/b": "a%2Fb", "$": "%24", "é": "%C3%A9", "+=": "%2B%3D"} {
		if got := uriEncode(in, false); got != want {
			t.Errorf("uriEncode(%q) = %q, want %q", in, got, want)
		}
	}
	if got := uriEncode("/a b/c", true); got != "/a%20b/c" {
		t.Errorf("path encoding keeps slashes: got %q", got)
	}
	if got := canonicalQuery(url.Values{"b": {"2", "1"}, "a": {"x y"}}); got != strings.Join([]string{"a=x%20y", "b=1", "b=2"}, "&") {
		t.Errorf("canonicalQuery sorts by key then value: got %q", got)
	}
}

// A key with a session token, as the gateway signs for R2's temporary credentials: x-amz-security-token is on
// the request before signV4 runs, so it is a signed header. The expected values were computed by botocore
// 1.44.23's SigV4Auth (service s3, region auto) over the same request, date and keys, with and without the
// token, so they pin the signer against an implementation it is not.
func TestSignV4SessionTokenAgainstBotocore(t *testing.T) {
	when := time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)
	const payload = "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824" // SHA-256 of "hello"
	for _, c := range []struct{ token, signed, sig string }{
		{"FQoGZXIvYXdzEXAMPLETOKEN/+=", "host;x-amz-content-sha256;x-amz-date;x-amz-security-token",
			"bc432d92ea6e6bb64d4157f8452109fc35cc57360028c977dd193d8278a61b7a"},
		{"", "host;x-amz-content-sha256;x-amz-date", "973598d7f554d9a3e39bb62f80faff62fd898cb4ea437de5d674294568907376"},
	} {
		u := &url.URL{Scheme: "https", Host: "acct.r2.cloudflarestorage.com", Path: "/bucket/prifly-400-7/a.ltx",
			RawPath: uriEncode("/bucket/prifly-400-7/a.ltx", true), RawQuery: "x-id=PutObject"}
		req := &http.Request{Method: "PUT", URL: u, Header: http.Header{}}
		if c.token != "" {
			req.Header.Set("X-Amz-Security-Token", c.token)
		}
		signV4(req, payload, "auto", "KEYID", "SECRET", when)
		want := "AWS4-HMAC-SHA256 Credential=KEYID/20261211/auto/s3/aws4_request, SignedHeaders=" + c.signed + ", Signature=" + c.sig
		if got := req.Header.Get("Authorization"); got != want {
			t.Errorf("token %q: Authorization\n got %s\nwant %s", c.token, got, want)
		}
	}
}
