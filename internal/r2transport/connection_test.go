package r2transport

import (
	"crypto/tls"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"
)

func TestTheConnectionAddsNothing(t *testing.T) {
	asked := 0
	back := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		w.Header().Set("Location", "/elsewhere")
		w.WriteHeader(http.StatusFound)
		io.WriteString(w, r.Proto+r.Header.Get("Accept-Encoding"))
	}))
	back.EnableHTTP2 = true // it is offered
	back.StartTLS()
	defer back.Close()
	roots := back.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
	resp, err := connection(&http.Transport{ForceAttemptHTTP2: true, TLSClientConfig: &tls.Config{RootCAs: roots}}).Get(back.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if body, _ := io.ReadAll(resp.Body); resp.StatusCode != http.StatusFound || string(body) != "HTTP/1.1" || asked != 1 {
		t.Errorf("%d, over %q, asked %d times", resp.StatusCode, body, asked)
	}
}

func TestARequestArrivesAsItWasSigned(t *testing.T) {
	key, now := Key{ID: Hide("KEYID"), Secret: Hide("SECRET")}, time.Now()
	var came string
	back := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		came = r.Method
		if _, _, err := authenticate(r, r.URL.Query(), map[string]Client{"KEYID": {Secret: key.Secret}}, "auto", now); err != nil {
			t.Errorf("%s %s: %v", r.Method, r.URL, err)
		}
	}))
	defer back.Close()
	storage, _ := url.Parse(back.URL)
	for _, r := range []Request{
		{Method: "PUT", Key: "a/x é+%2F//(*)~", Header: headers("If-Match", ` "e  f" `, "Range", "x")},
		{Method: "HEAD", Key: "a/x"},
		{Method: "GET", Query: query("list-type=2&prefix=a/%20%2B*")},
	} {
		out := r.at(*storage, "b")
		sign(out, hexSum(nil), key, "auto", now)
		resp, err := connection(&http.Transport{DisableKeepAlives: true}).Do(out)
		if err != nil || came != r.Method {
			t.Fatalf("%s came as %s, %v", r.Method, came, err)
		}
		resp.Body.Close()
	}
}
