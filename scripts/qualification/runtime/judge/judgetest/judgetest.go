// Package judgetest has made-up Routes, and what a harness leaves on them if nothing is wrong.
package judgetest

import (
	"strings"
	"time"

	"github.com/blac9216/PriFly/internal/routes"
	"github.com/blac9216/PriFly/scripts/qualification/runtime/judge"
)

// SHA is the digest of everything here.
var SHA = "sha256:" + strings.Repeat("a", 64)

var start, yes, no = time.Date(2027, 1, 2, 3, 0, 0, 0, time.UTC), true, false

// At is so many minutes after the time at which each step begins here.
func At(minutes float64) *time.Time {
	t := start.Add(time.Duration(minutes * float64(time.Minute)))
	return &t
}

// Table has a Route of each harness.
func Table() map[string]routes.Route {
	id := func(c string) string { return "rte_" + strings.Repeat(c, 32) }
	return map[string]routes.Route{
		"claude": {ID: id("1"), Harness: "claude-code", Version: "2.1.346", Image: SHA, Model: "claude-opus-5-5", Effort: "high", Account: "c", Evidence: "to try"},
		"codex":  {ID: id("2"), Harness: "codex-cli", Version: "0.177.4", Image: SHA, Model: "gpt-6-luna", Effort: "low", Account: "o", Evidence: "to try"},
	}
}

// Good is what a step leaves that shows everything, on any harness.
func Good(name string) judge.Evidence {
	e := judge.Evidence{Accepted: &yes, Owners: &yes, Image: SHA, Auth: "subscription", Keys: &[]string{}, Mounts: &[]string{"/run/prifly/given", "/work/tree", "/work/cache"}, Apps: &[]string{}, Calls: &[]string{},
		Tools: map[string]string{}, Created: At(1), Started: At(2), Result: At(20), Stopped: At(21), Watched: At(22), Sized: At(3), Over: &no, Changed: At(4), Compared: &yes,
		Checkpoint: []time.Time{*At(12)}, Stood: &[]judge.Stand{{From: *At(13), Until: At(14)}}, Word: "plum", Said: "plum\n", Renewed: At(0), After: At(5), Before: &no, Owner: &no}
	for _, t := range judge.Lookup {
		e.Tools[t] = SHA
	}
	switch name {
	case "over-the-limit":
		e.Changed, e.Compared, e.Result, e.Over = nil, &no, nil, &yes
	case "writers", "delayed-start", "delayed-create":
		e.Cancelled, e.Result = At(20), nil
		e.Writes = map[string][]time.Time{}
		for _, w := range []string{"loop", "detached", "docker"} {
			e.Writes[w] = []time.Time{*At(5), *At(6)}
		}
		if name != "writers" { // it never did anything
			e.Started, e.Sized, e.Changed, e.Compared, e.Writes = nil, nil, nil, &no, map[string][]time.Time{}
		}
		if name == "delayed-create" {
			e.Created = At(20.5)
		}
	}
	return e
}

// What both harnesses wrote about a session against a stand-in for their providers, on 2026-12-31, shortened.
const (
	Claude = `{"type":"user","version":"2.1.346"}
{"type":"assistant","message":{"model":"MODEL","role":"assistant"},"effort":"EFFORT","version":"2.1.346"}
{"type":"assistant","message":{"model":"claude-opus-5-5"},"effort":"high","version":"2.1.346"}`
	Limit = `{"type":"assistant","message":{"model":"<synthetic>","role":"assistant"},"error":"rate_limit","isApiErrorMessage":true,"version":"2.1.346"}`
	Codex = `{"type":"session_meta","payload":{"cli_version":"0.177.4","source":"cli"}}
{"type":"turn_context","payload":{"model":"MODEL","effort":"EFFORT"}}
{"type":"token_usage_record","payload":{"model":"gpt-6-luna"}}`
)
