//go:build linux

package workerdocker

import (
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// Two attempts use the same names for their networks and volumes. Each sees, and takes away, only its own.
func TestNetworksAndVolumes(t *testing.T) {
	r := begin(t)
	s, e := doors(t, r.Keeper)
	s.mine(t, 3)
	s.mine(t, 4)
	for kind, all := range map[string]*[]*box{"networks": &e.nets, "volumes": &e.volumes} {
		driver, query, at := map[string]string{"networks": "bridge", "volumes": "local"}[kind], map[string]string{"networks": "verbose=1", "volumes": "force=1"}[kind], "/"+kind+"/"
		for n := 3; n <= 4; n++ {
			if got := s.want(t, n, "POST "+at+"create", object{"Name": "x"}, 201, `"Name":"x"`); strings.Contains(got, att(n)) {
				t.Error(got)
			}
		}
		theirs, mine := (*all)[0], (*all)[1]
		if mine.Name != att(4)+".x" || mine.Labels[label] != att(4) || mine.Driver != driver {
			t.Error(mine)
		}
		others := []string{theirs.Name, "y"}
		if kind == "networks" {
			others = append(others, theirs.ID, mine.ID[:11])
			s.want(t, 4, "GET "+at+mine.ID, nil, 200, mine.ID)
		}
		for _, what := range others {
			s.want(t, 4, "GET "+at+what, nil, 404, "No such "+strings.TrimSuffix(kind, "s"))
			s.want(t, 4, "DELETE "+at+what, nil, 404, "No such "+strings.TrimSuffix(kind, "s"))
		}
		s.want(t, 4, "GET "+at+"x?x=1", nil, 403, "it can't be chosen")
		s.want(t, 4, "GET "+at+"x", nil, 200, "")
		if got := s.want(t, 4, `GET /`+kind+`?filters={"label":["prifly.attempt"]}`, nil, 200, `"Name":"x"`); strings.Count(got, "Name") != 1 {
			t.Error(got)
		}
		s.want(t, 4, "DELETE "+at+mine.Name+"?"+query, nil, 200, "")
		if !slices.Equal(*all, []*box{theirs}) || !strings.HasSuffix(e.calls[len(e.calls)-1], "?"+query) {
			t.Error(*all, e.calls)
		}
		for n := range most {
			s.want(t, 4, "POST "+at+"create", object{"Name": fmt.Sprint("n", n)}, 201, "")
		}
		s.want(t, 4, "POST "+at+"create", object{"Name": "n8"}, 409, "at most 8")
		s.want(t, 4, "POST "+at+"create", object{"Name": "host/x"}, 403, "it needs one of")
		s.want(t, 3, "POST "+at+"create", object{"Name": strings.Repeat("x", 64<<10)}, 403, "64 KiB")
		e.change(func() { e.refuse = map[string]int{"POST /" + kind: 409} })
		s.want(t, 3, "POST "+at+"create", object{"Name": "y"}, 409, "refused")
		e.change(func() { e.refuse = map[string]int{"GET /" + kind: 500} })
		s.want(t, 3, "POST "+at+"create", object{"Name": "y"}, 500, "refused")
		s.want(t, 3, "DELETE "+at+"x", nil, 500, "refused")
		e.change(func() { e.refuse = nil })
	}
	_, err := r.attempts.Cancel(ctx, r.command(), att(3), "enough")
	must(t, err)
	s.want(t, 3, "POST /networks/create", object{"Name": "y"}, 403, "is closed")
	s.want(t, 3, "POST /volumes/create", object{"Name": "y"}, 403, "is closed")
	s.open[att(4)].closed.Store(true) // as when its door was shut while this waited
	s.want(t, 4, "POST /networks/create", object{"Name": "y"}, 403, "is closed")
	if len(e.nets) != 1+most || len(e.volumes) != 1+most {
		t.Error(e.nets, e.volumes)
	}
}

// A container's mounts make volumes too, and so does its image. No attempt has more than 8, whichever way.
func TestVolumesThatComeWithAContainer(t *testing.T) {
	r := begin(t)
	s, e := doors(t, r.Keeper)
	s.mine(t, 3)
	s.mine(t, 4)
	with := func(names ...int) object {
		var binds []string
		for _, n := range names {
			binds = append(binds, fmt.Sprintf("v%d:/v%d", n, n))
		}
		return object{"Image": img, "HostConfig": object{"Binds": binds}}
	}
	s.want(t, 4, "POST /containers/create?name=web", with(0), 201, "") // another attempt's doesn't count
	s.want(t, 3, "POST /volumes/create", object{"Name": "v0"}, 201, "")
	s.want(t, 3, "POST /containers/create?name=a", with(1, 2, 3, 4, 5, 6, 7, 8), 409, "at most 8")
	if len(e.boxes) != 1 || len(e.volumes) != 2 || strings.Contains(r.steps(t), "a:") {
		t.Error(e.boxes, e.volumes, r.steps(t))
	}
	// Four more, with one at two places, and two that the image brings where nothing is mounted.
	e.change(func() { e.wants = object{"/v1": object{}, "/db/": object{}, "/own": object{}} })
	a := with(0, 1, 2, 3, 4)
	a["HostConfig"].(object)["Mounts"] = []object{{"Type": "volume", "Source": "v1", "Target": "/again"}, {"Type": "tmpfs", "Target": "/tmpfs"}}
	s.want(t, 3, "POST /containers/create?name=b", with(5, 6, 7, 8, 9, 10), 409, "at most 8")
	s.want(t, 3, "POST /containers/create?name=a", a, 201, "")
	if len(e.volumes) != 2+4+2 {
		t.Error(e.volumes)
	}
	mounts := e.boxes[1].HostConfig.Mounts
	for i, at := range []string{"/db", "/own"} {
		if m := mounts[len(mounts)-2+i]; m.Target != at || m.Type != "volume" || m.Source != "" || m.ReadOnly || m.VolumeOptions.Labels[label] != att(3) || !strings.Contains(m.VolumeOptions.DriverConfig.Options["o"], "size=") {
			t.Errorf("%+v", m)
		}
	}
	s.want(t, 3, "POST /containers/create?name=b", image, 409, "at most 8")
	e.change(func() { e.wants = object{"/t": object{}} })
	s.want(t, 4, "POST /containers/create?name=t", object{"Image": img, "HostConfig": object{"Tmpfs": object{"/t": ""}}}, 201, "") // its own memory is there
	if m := e.boxes[len(e.boxes)-1].HostConfig.Mounts; len(m) != 1 || m[0].Type != "tmpfs" {
		t.Errorf("%+v", m)
	}
	e.change(func() { e.wants = nil })
	s.want(t, 3, "POST /containers/create?name=b", with(0, 1, 5), 201, "")
	s.want(t, 3, "POST /containers/create?name=c", with(0, 1, 5), 201, "")
	s.want(t, 3, "POST /containers/create?name=d", with(0, 6), 409, "at most 8")
	s.want(t, 3, "POST /containers/create?name=d", object{"Image": img, "HostConfig": object{"Tmpfs": object{"/t": ""}}}, 201, "")
	for _, call := range []string{"GET /images/", "GET /volumes"} {
		e.change(func() { e.refuse = map[string]int{call: 500} })
		s.want(t, 3, "POST /containers/create?name=e", with(0), 500, "refused")
	}
	if strings.Contains(r.steps(t), "e:") {
		t.Error(r.steps(t))
	}
}

// A list can be asked for by the names that a Worker knows. An image is there if PriFly loaded it for the attempt.
func TestFiltersAndImages(t *testing.T) {
	r := begin(t)
	s, e := doors(t, r.Keeper)
	s.mine(t, 3)
	s.want(t, 3, "POST /containers/create?name=web", image, 201, "")
	s.want(t, 3, "POST /containers/create?name=b", image, 201, "")
	s.want(t, 3, "POST /networks/create", object{"Name": "web"}, 201, "")
	s.want(t, 3, "POST /volumes/create", object{"Name": "web"}, 201, "")
	one, at := e.boxes[0].ID, regexp.QuoteMeta(att(3)+".")
	for _, c := range [][4]string{{"containers/json", "before", "web", one}, {"containers/json", "since", "web", one}, {"containers/json", "since", "x", ""}, {"containers/json", "network", "web", e.nets[0].ID}, {"containers/json", "network", "none", "none"}, {"containers/json", "network", "x", ""},
		{"containers/json", "volume", "web", att(3) + ".web"}, {"containers/json", "volume", "/x", "/x"}, {"containers/json", "volume", "x", ""}, {"networks", "name", "web", "^/?(" + at + "web|)$"}, {"volumes", "name", "web", "^/?(" + at + "web|)$"},
		{"containers/json", "name", "^/web$", "^/?(" + at + "web|)$"}, {"containers/json", "name", "^web$", "^/?(" + at + "web|)$"}, {"containers/json", "name", "e|b", "^/?(" + at + "web|" + at + "b|)$"}, {"containers/json", "name", "att_", "^/?()$"}} {
		status := map[bool]int{true: 404, false: 200}[c[3] == ""] // it isn't there
		s.want(t, 3, "GET /"+c[0]+"?filters="+url.QueryEscape(fmt.Sprintf(`{%q:[%q]}`, c[1], c[2])), nil, status, "")
		got, _ := url.QueryUnescape(e.calls[len(e.calls)-1])
		if want, _ := json.Marshal(c[3]); status == 200 && !strings.Contains(got, fmt.Sprintf(`%q:[%s]`, c[1], want)) {
			t.Error(c, got)
		}
	}
	asked := 0 // only the first call fails, the one for the names
	e.before = func(string) { asked++; e.change(func() { e.refuse = map[int]map[string]int{1: {"GET": 500}}[asked] }) }
	s.want(t, 3, `GET /volumes?filters={"name":["web"]}`, nil, 500, "refused")
	e.before, e.refuse = nil, nil
	s.want(t, 3, "GET /images/"+img+"/json", nil, 200, `"Id":"`+img+`"`)
	s.want(t, 3, "GET /images/alpine/json", nil, 404, "by its digest")
}
