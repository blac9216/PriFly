//go:build linux

package launcher

import "testing"

func TestWhatAnAttemptMayAskFor(t *testing.T) {
	asked := func(user, place string) string {
		spec := good
		spec.User, spec.Mounts = user, []Mount{{"/srv", "/work/tree", false}, {"/srv", place, true}}
		if err := (Users{First: 5000, Last: 5009}).allow(spec); err != nil {
			return err.(*Error).Setting
		}
		return ""
	}
	for _, user := range []string{"", "0", "0:0", "00", "+0", "root", "1000", "5000", "a:b", "5000:", "5000:0", "0:5000", "5000:root", "4999:5000", "5000:4999", "5010:5000", "5000:5010", "05000:5000", "5000:5000 ", "5000:5000:5000", "4294972296:5000"} {
		if setting := asked(user, "/run/prifly/x"); setting != "User" {
			t.Errorf("user %q: refused for %q", user, setting)
		}
	}
	for _, place := range []string{"", "/", "/tmp", "/tmp/x", "/dev/shm", "/proc/x", "/etc/x", "/run/prifly", "/run/prifly/", "/run/prifly/x/", "/run/prifly/../../tmp", "/run/priflyx", "run/prifly/x", "/work", "/work/x", "/work/tree/x", "/work/treex"} {
		if setting := asked("5000:5000", place); setting != "Mounts" {
			t.Errorf("place %q: refused for %q", place, setting)
		}
	}
	for _, place := range []string{"/run/prifly/x", "/work/tree", "/work/cache"} {
		for _, user := range []string{"5000:5009", "5009:5000"} {
			if setting := asked(user, place); setting != "" {
				t.Errorf("%s at %s was refused for %q", user, place, setting)
			}
		}
	}
}

func TestCheckKeepsTheUsersApart(t *testing.T) {
	for _, c := range []struct {
		own, controller, herdr, first, last uint32
		good                                bool
	}{
		{10, 11, 12, 20, 29, true}, {0, 11, 12, 20, 29, false}, {10, 0, 12, 20, 29, false}, {10, 11, 11, 20, 29, false}, {10, 10, 12, 20, 29, false},
		{20, 11, 12, 20, 29, false}, {10, 29, 12, 20, 29, false}, {10, 11, 25, 20, 29, false}, {10, 11, 12, 0, 9, false}, {10, 11, 12, 29, 20, false},
	} {
		if err := (Users{Controller: c.controller, HerdR: c.herdr, First: c.first, Last: c.last}).Check(c.own); (err == nil) != c.good {
			t.Errorf("%+v: %v", c, err)
		}
	}
}

func TestWhatPilotGets(t *testing.T) {
	given := Mount{"/srv/given/p1", "/run/prifly/given", true}
	for _, c := range []struct {
		user   string
		pilot  bool
		mounts []Mount
		want   string
	}{
		{"6000:6000", true, []Mount{given}, ""}, {"5000:5000", false, []Mount{given, {"/srv/t", "/work/tree", false}}, ""},
		{"6000:6000", false, nil, "Pilot"}, {"5000:5000", true, nil, "Pilot"}, {"5000:6000", true, nil, "Pilot"}, {"6000:5000", true, nil, "Pilot"},
		{"6000:6000", true, []Mount{given, {"/srv/t", "/work/tree", true}}, "Mounts"}, {"6000:6000", true, []Mount{{"/srv/given/p1", "/run/prifly/given", false}}, "Mounts"},
	} {
		spec := good
		spec.User, spec.Pilot, spec.Mounts = c.user, c.pilot, c.mounts
		got := ""
		if err := (Users{First: 5000, Last: 5009, Pilot: 6000}).allow(spec); err != nil {
			got = err.(*Error).Setting
		}
		if got != c.want {
			t.Errorf("%+v was refused for %q", c, got)
		}
	}
	for pilot, good := range map[uint32]bool{0: true, 30: true, 10: false, 11: false, 12: false, 25: false} {
		if err := (Users{Controller: 11, HerdR: 12, First: 20, Last: 29, Pilot: pilot}).Check(10); (err == nil) != good {
			t.Errorf("Pilot's user is %d: %v", pilot, err)
		}
	}
}
