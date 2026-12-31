package github

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"sync"
	"time"

	"github.com/blac9216/PriFly/internal/providerops"
)

// App signs in as one installation of a GitHub App. Its key stays here. What others get is a token that GitHub ends after
// an hour, for one repository and with no more permissions than were asked for.
type App struct {
	API          string // https://api.github.com
	Issuer       string // the App's client ID
	Installation int64
	Repository   string                 // its name, without its owner
	Permissions  map[string]string      // without reading "metadata", which comes with every other one
	Key          func() ([]byte, error) // reads the App's private key, as GitHub gives it: PEM

	mu    sync.Mutex
	token string
	ends  time.Time
}

// Token gives a token. It asks for a new one ten minutes before the last one ends.
func (a *App) Token(ctx context.Context) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if time.Until(a.ends) > 10*time.Minute {
		return a.token, nil
	}
	signed, err := a.signed(time.Now())
	if err != nil {
		return "", err
	}
	ask, err := json.Marshal(map[string]any{"repositories": []string{a.Repository}, "permissions": a.Permissions})
	if err != nil {
		return "", err
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("%s/app/installations/%d/access_tokens", a.API, a.Installation), bytes.NewReader(ask))
	if err != nil {
		return "", err
	}
	r.Header = http.Header{"Authorization": {"Bearer " + signed}, "Accept": {"application/vnd.github+json"}, "X-Github-Api-Version": {"2026-03-10"}}
	answer, err := providerops.Client(30 * time.Second).Do(r)
	if err != nil {
		return "", err
	}
	defer answer.Body.Close()
	body, err := io.ReadAll(io.LimitReader(answer.Body, 1<<20))
	if err != nil || answer.StatusCode != http.StatusCreated { // the body of an error holds no token, but it is not needed either
		return "", errors.Join(err, fmt.Errorf("GitHub gives no token: %s", answer.Status))
	}
	var got struct {
		Token        string            `json:"token"`
		ExpiresAt    time.Time         `json:"expires_at"`
		Permissions  map[string]string `json:"permissions"`
		Repositories []struct {
			Name string `json:"name"`
		} `json:"repositories"`
	}
	if json.Unmarshal(body, &got) != nil || got.Token == "" {
		return "", errors.New("GitHub's answer holds no token")
	}
	if got.Permissions["metadata"] == "read" { // that is what comes by itself
		delete(got.Permissions, "metadata")
	}
	if !maps.Equal(got.Permissions, a.Permissions) || len(got.Repositories) != 1 || got.Repositories[0].Name != a.Repository {
		return "", fmt.Errorf("GitHub gives a token for %v and %v, not for what was asked", got.Repositories, got.Permissions)
	}
	a.token, a.ends = got.Token, got.ExpiresAt
	return a.token, nil
}

// signed is what proves to GitHub that this is the App: a JSON Web Token that lasts a few minutes.
func (a *App) signed(now time.Time) (string, error) {
	raw, err := a.Key()
	if err != nil {
		return "", err
	}
	block, _ := pem.Decode(raw)
	if block == nil {
		return "", errors.New("the App's key is not PEM")
	}
	key, err := x509.ParsePKCS1PrivateKey(block.Bytes)
	if err != nil {
		return "", errors.New("the App's key is no RSA key as GitHub gives it") // and nothing about what it is
	}
	claims, err := json.Marshal(map[string]any{"iat": now.Add(-time.Minute).Unix(), "exp": now.Add(5 * time.Minute).Unix(), "iss": a.Issuer})
	if err != nil {
		return "", err
	}
	in := base64.RawURLEncoding
	text := in.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`)) + "." + in.EncodeToString(claims)
	sum := sha256.Sum256([]byte(text))
	signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	return text + "." + in.EncodeToString(signature), err
}
