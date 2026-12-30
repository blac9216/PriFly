//go:build linux

package app

import (
	"encoding/json"
	"errors"
	"os"

	"github.com/blac9216/PriFly/internal/r2transport"
)

// secret reads the storage's key from its file, which only its owner may read. No error holds any of it.
func secret(path string) (r2transport.Key, error) {
	i, err := os.Stat(path)
	if err != nil {
		return r2transport.Key{}, err
	} else if !i.Mode().IsRegular() { // reading a pipe may never end
		return r2transport.Key{}, errors.New(path + " isn't a plain file")
	} else if i.Mode().Perm()&0o077 != 0 {
		return r2transport.Key{}, errors.New("others may read " + path)
	}
	b, err := os.ReadFile(path)
	var k struct{ ID, Secret, Token string }
	if err != nil {
		return r2transport.Key{}, err
	} else if json.Unmarshal(b, &k) != nil || k.ID == "" || k.Secret == "" {
		return r2transport.Key{}, errors.New(path + " holds no key")
	}
	return r2transport.Key{ID: r2transport.Hide(k.ID), Secret: r2transport.Hide(k.Secret), Token: r2transport.Hide(k.Token)}, nil
}
