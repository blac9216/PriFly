//go:build linux

package gittransport

import (
	"errors"
	"strings"
	"testing"
)

func TestHide(t *testing.T) {
	c, _, _ := begin(t)
	c.Dir = t.TempDir()
	key := "-----BEGIN RSA PRIV" + "ATE KEY-----\n" + strings.Repeat("MIIEowIBAAKCAQEAx3vN8qK2mR7tY5w\n", 4) + "-----END RSA PRIV" + "ATE KEY-----"
	gone, long := "[a line with a secret]", strings.Repeat(strings.Repeat("a word ", 20)+"\n\n", 200) // the scanner gets more empty lines for this
	for text, want := range map[string]string{
		"":                                "",
		"a\n\nb\n":                        "a\n\nb\n",
		"a\nx = " + secret + "\n+b\n-c\n": "a\n" + gone + "\n+b\n-c\n",
		secret + "\n" + secret:            gone + "\n" + gone,
		"a\n" + key + "\nb":               "a\n" + strings.Repeat(gone+"\n", 6) + "b",
		long + secret + "\nb\n" + secret:  long + gone + "\nb\n" + gone,
	} {
		if got, err := c.Hide(ctx, text); got != want || err != nil {
			t.Errorf("%.300q becomes %.300q, want %.300q, %v", text, got, want, err)
		}
	}
	// A line like one of go.sum isn't scanned, so what comes after it isn't found again. Then nothing is shown.
	if got, err := c.Hide(ctx, "example.com/token v1.1.0 h1:"+hash+"=\nx = "+secret+"\nb"); got != "" || !errors.Is(err, ErrHidden) || strings.Contains(err.Error(), secret) {
		t.Errorf("%q, %v", got, err)
	}
	c.Scanner = "/none"
	if got, err := c.Hide(ctx, "a"); got != "" || err == nil {
		t.Errorf("%q, %v", got, err)
	}
}
