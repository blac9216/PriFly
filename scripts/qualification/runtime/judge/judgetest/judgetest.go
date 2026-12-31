// Package judgetest has made-up Routes, and what the two harnesses write about a session.
package judgetest

import (
	"strings"

	"github.com/blac9216/PriFly/internal/routes"
)

// SHA is the digest of everything here.
var SHA = "sha256:" + strings.Repeat("a", 64)

// Table has a Route of each harness.
func Table() map[string]routes.Route {
	id := func(c string) string { return "rte_" + strings.Repeat(c, 32) }
	return map[string]routes.Route{
		"claude": {ID: id("1"), Harness: "claude-code", Version: "2.1.346", Image: SHA, Model: "claude-opus-5-5", Effort: "high", Account: "c", Evidence: "to try"},
		"codex":  {ID: id("2"), Harness: "codex-cli", Version: "0.177.4", Image: SHA, Model: "gpt-6-luna", Effort: "low", Account: "o", Evidence: "to try"},
	}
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
