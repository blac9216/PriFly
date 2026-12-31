package providerops

import (
	"context"
	"net/http"
	"time"
)

// Client is what a profile sends with. Go's own repeats some requests by itself: on a connection that the other side has
// closed meanwhile, over HTTP/2, and after a redirect. This one sends each once, on a connection of its own.
func Client(timeout time.Duration) *http.Client {
	via := &http.Transport{Proxy: http.ProxyFromEnvironment, DisableKeepAlives: true, Protocols: new(http.Protocols)}
	via.Protocols.SetHTTP1(true)
	return &http.Client{Timeout: timeout, Transport: via, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// Later waits, for a profile whose refusal may be the answer to a second copy of its request while the first is still being
// carried out. An error says that the caller has gone before. Only a test changes it, so that it needn't wait.
var Later = func(ctx context.Context, wait time.Duration) error {
	select {
	case <-time.After(wait):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
