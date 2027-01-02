// Package app puts PriFly's parts together.
package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Settings are the program's, from its file. They hold no secret.
type Settings struct {
	Factory    string            `json:"factory"` // whose machine this is, "" if that isn't known yet
	Dir        string            `json:"dir"`     // of the local state
	Short      string            `json:"short"`   // a folder with a short path, for Litestream's socket
	Owner      string            `json:"owner_socket"`
	Work       string            `json:"work_socket"`
	User       uint32            `json:"owner_user"`
	OwnerActor string            `json:"owner_actor"`
	Actor      string            `json:"actor"` // PriFly's own
	Actors     map[uint32]string `json:"actors"`
	Storage    string            `json:"storage"` // its address
	Bucket     string            `json:"bucket"`
	Region     string            `json:"region"`
	Key        string            `json:"key_file"`
	Litestream string            `json:"litestream"` // the program's file
}

// needed are the names that have no default: without the owner's user, root would be the owner.
var needed = []string{"dir", "owner_socket", "work_socket", "owner_user", "owner_actor", "storage", "bucket", "region", "key_file", "short", "actor", "litestream"}

var actor = regexp.MustCompile(`^act_[0-9a-f]{32}$`)

// Read reads the settings. A name that it doesn't know is an error, so that a mistyped one isn't left out in silence,
// and so is a missing one.
func Read(file string) (s Settings, err error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return s, err
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(&s); err != nil {
		return s, fmt.Errorf("the settings: %w", err)
	}
	if _, err := d.Token(); err != io.EOF {
		return s, errors.New("the settings: more follows them")
	}
	var is map[string]json.RawMessage
	_ = json.Unmarshal(b, &is) // it was read just now
	for _, name := range needed {
		if v := string(is[name]); v == "" || v == `""` || v == "null" {
			return s, fmt.Errorf("the settings: %s is missing", name)
		}
	}
	for name, path := range map[string]string{"dir": s.Dir, "owner_socket": s.Owner, "work_socket": s.Work, "key_file": s.Key, "short": s.Short, "litestream": s.Litestream} {
		if !filepath.IsAbs(path) { // else it would depend on where the program is started
			return s, fmt.Errorf("the settings: %s has to begin with /", name)
		}
	}
	if at, err := url.Parse(s.Storage); len(s.Short) > 87 { // the path of Litestream's socket has up to 20 more, and Linux allows 107
		return s, fmt.Errorf("the settings: short has %d bytes, and may have 87", len(s.Short))
	} else if !actor.MatchString(s.Actor) { // a start would find out only once its grant is used up
		return s, errors.New("the settings: actor has to be act_ and 32 digits of 0 to 9 and a to f")
	} else if err != nil || !strings.HasPrefix(s.Storage, "https://") || at.Hostname() == "" {
		return s, errors.New("the settings: storage has to begin with https://, and name a host")
	}
	return s, nil
}
