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
		if err := (Users{c.controller, c.herdr, c.first, c.last}).Check(c.own); (err == nil) != c.good {
			t.Errorf("%+v: %v", c, err)
		}
	}
}
