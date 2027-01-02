package scheduler

import (
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strings"
)

// going are the states of work that was begun and isn't merged. Its branch may still change, and it is merged later.
var going = []string{"IMPLEMENTING", "IN_REVIEW", "ACCEPTED", "MERGE_PENDING"}

// conflicts holds an item while begun work may change the same: the plan gave both a key, or predicts the same files. A
// prediction is a guess, and so careful in one direction only: work that isn't shown to be independent waits.
func (l *look) conflicts() {
	repository := id(l.rec["repository"])
	keys, known := l.keys(l.rec)
	for _, other := range l.owned("work_item", id(l.rec["project"])) {
		if !slices.Contains(going, text(other["state"])) {
			continue
		}
		theirs, said := l.keys(other)
		same := []string{}
		for _, key := range keys {
			if slices.Contains(theirs, key) {
				same = append(same, "the key "+key)
			}
		}
		if id(other["repository"]) == repository {
			for _, a := range paths(l.rec) {
				for _, b := range paths(other) {
					if overlap(a, b) {
						same = append(same, a)
					}
				}
			}
		}
		if !known || !said {
			same = append(same, "nobody knows what: a lane has no saved keys")
		}
		if len(same) > 0 {
			l.wait(Collision, fmt.Sprintf("%s is %s, and may change the same: %s", id(other), other["state"], strings.Join(slices.Compact(same), ", ")), id(other))
		}
	}
}

// keys are the collision keys that the plan gave an item. An import saves them as the name of its lane: "lan", the repository and
// the keys. An item without any has its own ID there, which is no key: it equals nothing of another item's.
func (l *look) keys(rec object) (keys []string, known bool) {
	name, err := l.v.Name(l.ctx, id(rec["lane"]))
	if err != nil {
		l.err = err
		return nil, false
	}
	var words []string
	if json.Unmarshal([]byte(name), &words) != nil || len(words) < 3 || words[0] != "lan" {
		return nil, false
	}
	return words[2:], true
}

func paths(rec object) (out []string) {
	list, _ := rec["predicted_footprint"].([]any)
	for _, p := range list {
		out = append(out, text(p))
	}
	return out
}

// overlap says whether two predicted paths can be the same file. A folder may be named without its slash. From a "*" on, everything fits.
func overlap(a, b string) bool {
	a, openA := prefix(a)
	b, openB := prefix(b)
	return a == b || strings.HasPrefix(b, a+"/") || strings.HasPrefix(a, b+"/") || openA && strings.HasPrefix(b, a) || openB && strings.HasPrefix(a, b)
}

func prefix(p string) (start string, open bool) {
	folder := strings.HasSuffix(p, "/")
	p = strings.TrimPrefix(path.Clean("/"+p), "/")
	if start, _, open = strings.Cut(p, "*"); open {
		return start, true
	}
	if folder && p != "" {
		p += "/"
	}
	return p, folder || p == ""
}
