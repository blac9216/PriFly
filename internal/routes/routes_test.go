package routes

import (
	"strings"
	"testing"
)

const (
	one   = "rte_7b1e4c9a2d5f4e60b8a3f7c1d9e2065b"
	two   = "rte_c5f0d0a4e1b24a7f9d3c6b8e7a2f1093"
	build = "implementer.implementation/v1"
	pin   = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
	table = `{"policy": "p1", "accounts": {
		"claude-main": {"harness": "claude-code", "auth": "subscription", "overage": "off", "refresh": "not proved", "concurrent": 1},
		"codex-main": {"harness": "codex-cli", "auth": "subscription", "overage": "not offered", "refresh": "proved", "concurrent": 2}},
	"routes": {
		"claude": {"id": "` + one + `", "harness": "claude-code", "version": "2.1.346", "image": "` + pin + `", "model": "claude-opus-5-6", "effort": "high", "account": "claude-main", "evidence": "run 1"},
		"codex": {"id": "` + two + `", "harness": "codex-cli", "version": "0.177.4", "image": "` + pin + `", "model": "gpt-5.6-sol", "effort": "xhigh", "account": "codex-main", "evidence": "run 2"}},
	"jobs": {"` + build + `": ["claude", "codex"]}}`
)

func TestATableAdmitsOnlyExactSubscriptions(t *testing.T) {
	if _, err := Read([]byte(table)); err != nil {
		t.Fatal(err)
	}
	for _, c := range [][3]string{
		{`"auth": "subscription", "overage": "off"`, `"auth": "api_key", "overage": "off"`, "isn't a subscription"},
		{`"overage": "off"`, `"overage": "on"`, "cost more"},
		{`"overage": "off", `, ``, "cost more"},
		{`"overage": "off"`, `"overage": "off", "api_key": "x"`, "unknown object member"},
		{`"not proved", "concurrent": 1`, `"not proved", "concurrent": 2`, "can't run 2"},
		{`"not proved", "concurrent": 1`, `"not proved", "concurrent": 0`, "can't run 0"},
		{`"refresh": "not proved", `, ``, "doesn't say"},
		{`{"harness": "codex-cli", "auth"`, `{"harness": "other", "auth"`, "isn't an admitted harness"},
		{`"claude-opus-5-6"`, `"opus"`, "exact name"},
		{`"claude-opus-5-6"`, `"opus[1m]"`, "exact name"},
		{`"claude-opus-5-6"`, `"claude-opus-latest"`, "exact name"},
		{`"claude-opus-5-6"`, `"--model"`, "exact name"},
		{`"effort": "high"`, `"effort": "default"`, "isn't an effort"},
		{`"effort": "high"`, `"effort": ""`, "isn't an effort"},
		{`"2.1.346"`, `"2.1"`, "doesn't pin"},
		{`"version": "2.1.346", "image": "` + pin, `"version": "2.1.346", "image": "worker:latest`, "doesn't pin"},
		{one, two, "no ID of its own"},
		{one, "claude", "no ID of its own"},
		{`"run 1"`, `""`, "nothing admits"},
		{`"account": "claude-main"`, `"account": "codex-main"`, "no account"},
		{`"account": "claude-main"`, `"account": "x"`, "no account"},
		{`"claude-main": {`, `"-a": {`, "name of an account"},
		{`["claude", "codex"]`, `["claude", "claude"]`, "twice"},
		{`["claude", "codex"]`, `["x"]`, "unknown"},
		{build, "implementer.other/v1", "no job"},
		{`"policy": "p1"`, `"policy": ""`, "no name"},
		{`["claude", "codex"]}}`, `["claude", "codex"]}} {}`, "after top-level value"},
		{`"overage": "off"`, `"overage": "on", "overage": "off"`, "duplicate"},
		{`"overage": "off"`, `"Overage": "on", "overage": "off"`, "unknown object member"},
		{`{"id": "` + one, `{"id": "` + two, "codex has no ID of its own"}, // by name, so each reading says the same
	} {
		changed := strings.Replace(table, c[0], c[1], 1)
		if _, err := Read([]byte(changed)); changed == table || err == nil || !strings.Contains(err.Error(), c[2]) {
			t.Errorf("%s became %s: %v", c[0], c[1], err)
		}
	}
}
