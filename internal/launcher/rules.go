//go:build linux

package launcher

import (
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"
)

// Users keeps the parts of the stack apart. A number stands for a user and for a group.
type Users struct {
	Controller, HerdR uint32 // the users that may ask the launcher. Each has its own requests.
	First, Last       uint32 // the range that is kept for attempts
}

// Check refuses numbers that would mix the parts. own is the launcher's user, and groups are all of its groups.
func (u Users) Check(own uint32, groups ...int) error {
	if u.First == 0 || u.First > u.Last {
		return fmt.Errorf("%d to %d is not a range of users for attempts", u.First, u.Last)
	}
	users := map[uint32]bool{0: true}
	for _, user := range []uint32{own, u.Controller, u.HerdR} {
		if users[user] || u.First <= user && user <= u.Last {
			return fmt.Errorf("user %d is root, has two parts to play, or is in the range for attempts", user)
		}
		users[user] = true
	}
	for _, group := range groups {
		if int64(u.First) <= int64(group) && int64(group) <= int64(u.Last) {
			return fmt.Errorf("the launcher's group %d is in the range for attempts", group)
		}
	}
	return nil
}

var numbers = regexp.MustCompile(`^([1-9][0-9]{0,9}):([1-9][0-9]{0,9})$`)

// allow refuses what no attempt may have, before the engine is asked.
func (u Users) allow(spec Spec) error {
	fail := func(setting, format string, a ...any) error {
		return &Error{Call: "create", Outcome: Refused, Setting: setting, Err: fmt.Errorf(format, a...)}
	}
	ids := numbers.FindStringSubmatch(spec.User)
	if ids == nil {
		return fail("User", "%q is not a user and a group, as two plain numbers other than 0", spec.User)
	}
	for _, id := range ids[1:] {
		if n, _ := strconv.ParseUint(id, 10, 64); n < uint64(u.First) || n > uint64(u.Last) {
			return fail("User", "%q is not in the range for attempts, %d to %d", spec.User, u.First, u.Last)
		}
	}
	for _, m := range spec.Mounts {
		below := strings.HasPrefix(m.Target, "/run/prifly/")
		if path.Clean(m.Target) != m.Target || !below && m.Target != "/work/tree" && m.Target != "/work/cache" {
			return fail("Mounts", "%q is not a place for a mount", m.Target)
		}
	}
	return nil
}
