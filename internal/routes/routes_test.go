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
		{`"2.1.346"`, `"2.1"`, "doesn't pin"},
		{`"2.1.346"`, `"2.1.346-beta"`, "doesn't pin"},
		{`"2.1.346"`, `"v2.1.346"`, "doesn't pin"},
		{pin, pin + "0", "doesn't pin"},
		{pin, "x" + pin, "doesn't pin"},
		{one, one + "0", "no ID of its own"},
		{one, "x" + one, "no ID of its own"},
		{`"version": "2.1.346", "image": "` + pin, `"version": "2.1.346", "image": "worker:latest`, "doesn't pin"},
		{one, two, "no ID of its own"},
		{one, "claude", "no ID of its own"},
		{`"run 1"`, `""`, "nothing admits"},
		{`"account": "claude-main"`, `"account": "codex-main"`, "no account"},
		{`"account": "claude-main"`, `"account": "x"`, "no account"},
		{`"claude-main": {`, `"-a": {`, "name of an account"},
		{`"claude-main": {`, `"a b": {`, "name of an account"},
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
		if got, err := Read([]byte(changed)); changed == table || err == nil || got.Policy != "" || !strings.Contains(err.Error(), c[2]) {
			t.Errorf("%s became %s: %v", c[0], c[1], err)
		}
	}
}

func TestAModelIsExactAndAnEffortIsReal(t *testing.T) {
	for _, c := range []struct{ is, good, bad string }{
		{`"claude-opus-5-6"`, "claude-opus-5 claude-fable-5-2 claude-sonnet-4-6 claude-sonnet-4-6[1m] claude-opus-4-10 claude-haiku-4-5-20251001 claude-opus-10-1",
			"default best opus sonnet haiku fable opusplan opus[1m] claude-haiku-4-5 claude-opus-4-5 claude-opus-4-1 claude-opus-4 claude-opus-latest claude-opus-5-latest claude-opus-5-6x x-claude-opus-5-6 --model gpt-5.6-sol claude-opus-5-6[2m] "},
		{`"gpt-5.6-sol"`, "gpt-6.3-astra gpt-6-luna gpt-5.1-codex-mini gpt-5.4-2026-03-05", "gpt-5.6 gpt-5 gpt-latest gpt-5.6-latest gpt-5-chat-latest gpt-5.6-sol[1m] xgpt-5.6-sol -m claude-opus-5-6 "},
		{`"high"`, "low medium high xhigh max", "default auto unset ultracode ultra none hgih High "},
		{`"xhigh"`, "low medium high xhigh max ultra", "default auto unset none minimal hgih XHigh "},
	} {
		for want, names := range map[bool]string{true: c.good, false: c.bad} {
			for _, name := range strings.Split(names, " ") { // the last bad one is empty
				if _, err := Read([]byte(strings.Replace(table, c.is, `"`+name+`"`, 1))); (err == nil) != want {
					t.Errorf("%q in place of %s: %v", name, c.is, err)
				}
			}
		}
	}
}
