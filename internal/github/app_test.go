package github

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestASignIn(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	const right = `"permissions":{"contents":"write","metadata":"read"},"repositories":[{"name":"one"}]`
	asked, answer, lasts, status := 0, right, time.Hour, http.StatusCreated
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		var claims struct {
			Iat, Exp int64
			Iss      string
		}
		part := strings.Split(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), ".")
		if len(part) != 3 {
			t.Error(r.Header)
			return
		}
		head, _ := base64.RawURLEncoding.DecodeString(part[0])
		middle, _ := base64.RawURLEncoding.DecodeString(part[1])
		signature, _ := base64.RawURLEncoding.DecodeString(part[2])
		sum := sha256.Sum256([]byte(part[0] + "." + part[1]))
		err := json.Unmarshal(middle, &claims)
		if now := time.Now().Unix(); err != nil || rsa.VerifyPKCS1v15(&key.PublicKey, crypto.SHA256, sum[:], signature) != nil || !strings.Contains(string(head), `"RS256"`) ||
			claims.Iss != "client" || claims.Iat > now-50 || claims.Exp <= now || claims.Exp > now+600 {
			t.Errorf("%s %s %v", head, middle, err)
		}
		if body, _ := io.ReadAll(r.Body); r.Header.Get("X-Github-Api-Version") != "2026-03-10" || r.Method+r.URL.Path != "POST/app/installations/7/access_tokens" || string(body) != `{"permissions":{"contents":"write"},"repositories":["one"]}` {
			t.Errorf("%s %s %s", r.Method, r.URL, body)
		}
		w.WriteHeader(status)
		fmt.Fprintf(w, `{"token":"token %d","expires_at":%q,%s}`, asked, time.Now().Add(lasts).UTC().Format(time.RFC3339), answer)
	}))
	defer s.Close()
	pemKey := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	app := func() *App {
		return &App{API: s.URL, Issuer: "client", Installation: 7, Repository: "one", Permissions: map[string]string{"contents": "write"}, Key: func() ([]byte, error) { return pemKey, nil }}
	}
	want := func(a *App, token string, requests int) {
		t.Helper()
		if got, err := a.Token(context.Background()); got != token || (err == nil) != (token != "") || asked != requests {
			t.Errorf("%q, not %q; asked %d times, not %d; %v", got, token, asked, requests, err)
		} else if err != nil && (strings.Contains(err.Error(), fmt.Sprintf("token %d", asked)) || strings.Contains(err.Error(), "PRIVATE")) {
			t.Error("the error holds a secret:", err)
		}
	}
	a := app()
	var both sync.WaitGroup
	for range 4 {
		both.Go(func() { a.Token(context.Background()) }) // at once, and it is asked for once
	}
	both.Wait()
	want(a, "token 1", 1)
	want(a, "token 1", 1) // it is still good
	lasts, a = 9*time.Minute, app()
	want(a, "token 2", 2)
	want(a, "token 3", 3) // it ends too soon to be used again
	lasts = time.Hour
	for i, wrong := range []string{
		`"permissions":{"contents":"write","actions":"write"},"repositories":[{"name":"one"}]`,
		`"permissions":{"contents":"write","metadata":"write"},"repositories":[{"name":"one"}]`,
		`"permissions":{"contents":"write"},"repositories":[{"name":"one"},{"name":"two"}]`,
		`"permissions":{"contents":"write"},"repositories":[{"name":"two"}]`,
		`"permissions":{"contents":"write"}`,
		right + `,"token":""`,
		right + `,"more":"` + strings.Repeat("x", 1<<20) + `"`,
	} {
		answer, a = wrong, app()
		want(a, "", 4+2*i)
		want(a, "", 5+2*i) // and nothing of it is kept
	}
	status, answer = http.StatusUnauthorized, right
	want(app(), "", 18)
	if _, err := app().Token(context.Background()); err == nil || !strings.Contains(err.Error(), "401") {
		t.Error("it doesn't say why:", err)
	}
	a = app()
	a.Key = func() ([]byte, error) { return pemKey, io.ErrUnexpectedEOF }
	want(a, "", 19) // the key can't be read
	pemKey = []byte("PRIVATE")
	want(app(), "", 19)
	pemKey = pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: []byte("PRIVATE")})
	want(app(), "", 19)
}
