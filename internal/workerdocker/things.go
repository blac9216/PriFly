//go:build linux

package workerdocker

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strings"
)

// add makes a network or a volume. Its label says whose it is, since no attempt can choose that.
func (d *Door) add(w http.ResponseWriter, r *http.Request, kind string, body []byte) error {
	_, body, err := d.place(kind == "volumes", body)
	if err != nil {
		return err
	}
	var got json.RawMessage
	err = d.alone(r.Context(), func() error {
		all, err := d.engine.list(r.Context(), "/"+kind, d.Attempt)
		if err := errors.Join(err, d.keep.May(r.Context(), d.Attempt)); err != nil {
			return err
		} else if len(all) >= most {
			return ErrMost
		}
		return d.engine.call(r.Context(), "POST", "/"+kind+"/create", nil, body, &got)
	})
	if err == nil {
		say(w, http.StatusCreated, json.RawMessage(d.own(got)))
	}
	return err
}

// named is what the engine calls the attempt's network or volume of this name, or with an ID that begins so.
func (d *Door) named(ctx context.Context, kind, what string) (string, error) {
	all, err := d.engine.things(ctx, "/"+kind, d.Attempt)
	if err != nil {
		return "", err
	}
	for _, o := range all {
		if o.Name == d.prefix()+what || o.Name == what || len(what) >= 12 && strings.HasPrefix(o.ID, what) {
			return o.ID, nil
		}
	}
	return "", answered{http.StatusNotFound, []byte(`{"message": "No such ` + strings.TrimSuffix(kind, "s") + `"}`)}
}

// like is a pattern for what the engine calls the attempt's things in this list whose names the Worker's pattern fits.
func (d *Door) like(ctx context.Context, path, pattern string) (string, error) {
	fits, err := regexp.Compile(pattern)
	if err != nil || path == "/events" { // which has no such filter, nor an end
		return "", refused{"name", "a list can't be asked for by it"}
	}
	all, err := d.engine.things(ctx, path, d.Attempt)
	out := "^/?("
	for _, o := range all {
		at := strings.TrimPrefix(cmp.Or(append(o.Names, o.Name)...), "/")
		if name := strings.TrimPrefix(at, d.prefix()); fits.MatchString(name) || fits.MatchString("/"+name) {
			out += regexp.QuoteMeta(at) + "|"
		}
	}
	return out + ")$", err
}

// mounts is what the settings of a container say of its mounts.
type mounts struct {
	Image      string
	HostConfig struct {
		Mounts []struct{ Type, Source, Target string }
	}
}

// cover mounts a volume of the attempt's own at each place where the image wants one. The engine would make one there
// without PriFly's label and without a limit. It has no name, so it goes with its container.
func (d *Door) cover(ctx context.Context, settings []byte) ([]byte, error) {
	c, all := mounts{}, object{}
	var image struct{ Config struct{ Volumes object } }
	err := errors.Join(json.Unmarshal(settings, &c), json.Unmarshal(settings, &all), d.engine.call(ctx, "GET", "/images/"+c.Image+"/json", nil, nil, &image))
	if err != nil {
		return nil, err
	}
	host := all["HostConfig"].(object)
	for _, at := range slices.Sorted(maps.Keys(image.Config.Volumes)) {
		at = path.Clean(at)
		if !slices.ContainsFunc(c.HostConfig.Mounts, func(m struct{ Type, Source, Target string }) bool { return m.Target == at }) {
			host["Mounts"] = append(host["Mounts"].([]any), object{"Type": "volume", "Target": at, "VolumeOptions": d.volume()})
		}
	}
	return json.Marshal(all)
}

// fits refuses a container that would bring too many volumes: the engine makes each that isn't there yet.
func (d *Door) fits(ctx context.Context, settings []byte) error {
	var c mounts
	if err := json.Unmarshal(settings, &c); err != nil {
		return err
	}
	all := map[string]string{}
	for i, m := range c.HostConfig.Mounts {
		if m.Type == "volume" {
			all[cmp.Or(m.Source, fmt.Sprint("/", i))] = "" // one without a name is always new
		}
	}
	if len(all) == 0 {
		return nil
	}
	there, err := d.engine.list(ctx, "/volumes", d.Attempt)
	maps.Copy(all, there)
	if err == nil && len(all) > most {
		err = ErrMost
	}
	return err
}
