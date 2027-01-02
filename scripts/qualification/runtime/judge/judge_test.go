package judge_test

import (
	"reflect"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/blac9216/PriFly/scripts/qualification/judged"
	"github.com/blac9216/PriFly/scripts/qualification/runtime/judge"
	"github.com/blac9216/PriFly/scripts/qualification/runtime/judge/judgetest"
)

func TestWhatRanIsReadFromTheHarnessesOwnRecord(t *testing.T) {
	const both, effort, model = "UNKNOWN: the model that ran", "UNKNOWN: the effort that ran", "UNKNOWN: the model that ran"
	for _, c := range []struct {
		route, record, model, effort, is string
		why                              []string
	}{
		{"claude", judgetest.Claude, "claude-opus-5-5", "high", judged.Pass, nil},
		{"codex", judgetest.Codex, "gpt-6-luna", "low", judged.Pass, nil},
		{"claude", judgetest.Claude + "\n" + judgetest.Limit + "\n" + `{"type":"summary"}`, "claude-opus-5-5", "high", judged.Pass, nil},
		{"claude", judgetest.Limit, "", "", judged.Unknown, []string{model, effort}},
		{"claude", judgetest.Claude, "claude-haiku-5-5", "high", judged.Fail, []string{"the model claude-haiku-5-5 ran, and claude-opus-5-5 was asked for"}},
		{"codex", judgetest.Codex, "gpt-6-luna", "high", judged.Fail, []string{"the effort high ran, and low was asked for"}},
		{"claude", judgetest.Claude, "claude-opus-5-5", "", judged.Unknown, []string{effort}},
		{"codex", judgetest.Codex, "", "low", judged.Unknown, []string{model}},
		{"codex", judgetest.Codex, "", "high", judged.Fail, []string{model, "the effort high ran, and low was asked for"}},
		{"codex", judgetest.Codex + "\n" + `{"type":"event_msg","payload":{"type":"model_reroute"}}`, "gpt-6-luna", "low", judged.Unknown, []string{model}},
		{"codex", judgetest.Codex + "\n" + `{"type":"token_usage_record","payload":{}}`, "gpt-6-luna", "low", judged.Unknown, []string{model}},
		{"claude", judgetest.Claude + "\n" + `{"type":"assistant","message":{"model":"claude-opus-5-5"},"effort":"high"}`, "claude-opus-5-5", "high", judged.Unknown, []string{"UNKNOWN: the version that ran"}},
		{"claude", judgetest.Claude + "\n" + strings.Replace(judgetest.Limit, "2.1.346", "2.1.400", 1), "claude-opus-5-5", "high", judged.Fail, []string{"the version 2.1.400 ran, and 2.1.346 was asked for"}},
		{"claude", judgetest.Claude + "\n" + `{"type":"user","version":"2.1.400"}`, "claude-opus-5-5", "high", judged.Fail, []string{"the version 2.1.400 ran, and 2.1.346 was asked for"}},
		{"codex", judgetest.Codex, "", "", judged.Unknown, []string{both, effort}},
		{"codex", "", "", "", judged.Unknown, []string{"UNKNOWN: the version that ran", model, effort}},
		{"codex", judgetest.Codex + "\n" + `{"type":"event_msg","payload":{"type":"model_reroute","from_model":"gpt-6-luna","to_model":"gpt-6-mini"}}`, "gpt-6-luna", "low", judged.Fail, []string{"the model gpt-6-mini ran, and gpt-6-luna was asked for"}},
		{"codex", judgetest.Codex + "\n" + `{"type":"token_usage_record","payload":{"model":"gpt-9"}}`, "gpt-6-luna", "low", judged.Fail, []string{"the model gpt-9 ran, and gpt-6-luna was asked for"}},
		{"claude", strings.ReplaceAll(judgetest.Claude, "2.1.346", "2.1.400"), "claude-opus-5-5", "high", judged.Fail, []string{"the version 2.1.400 ran, and 2.1.346 was asked for"}},
		{"codex", strings.Replace(judgetest.Codex, "0.177.4", "0.178.0", 1), "gpt-6-luna", "low", judged.Fail, []string{"the version 0.178.0 ran, and 0.177.4 was asked for"}},
	} {
		r, v := judgetest.Table()[c.route], judged.Verdict{Is: judged.Pass}
		s, err := judge.ReadSession(r.Harness, strings.NewReader(strings.NewReplacer("MODEL", c.model, "EFFORT", c.effort).Replace(c.record)))
		s.Judge(&v, r)
		if want := (judged.Verdict{Is: c.is, Reasons: c.why}); err != nil || !reflect.DeepEqual(v, want) {
			t.Errorf("%+v, %v, want %+v", v, err, want)
		}
	}
}

func TestAnOddLineOfASessionIsAnError(t *testing.T) {
	for _, odd := range []string{`{"type":"event_msg","pay`, `{"type":"event_msg","pay` + "\n" + judgetest.Codex, `{"type":"turn_context","payload":{"model":["gpt-9"]}}`, `{"type":"token_usage_record","payload":{"model":9}}`, `{"type":5}`, `{"payload":{}}`, `[]`} {
		if s, err := judge.ReadSession("codex-cli", strings.NewReader(judgetest.Codex+"\n"+odd)); err == nil {
			t.Errorf("%s: %+v", odd, s)
		}
	}
	for _, odd := range []string{`{"type":"assistant","message":{"model":"claude-haiku-5-5"},"effort":{"level":"low"},"version":"2.1.346"}`, `{"type":"user","version":5}`} {
		if s, err := judge.ReadSession("claude-code", strings.NewReader(judgetest.Claude+"\n"+odd)); err == nil {
			t.Errorf("%s: %+v", odd, s)
		}
	}
	if s, err := judge.ReadSession("codex-cli", iotest.TimeoutReader(strings.NewReader(judgetest.Codex+"\n"))); err == nil {
		t.Errorf("read halfway: %+v", s)
	}
	if _, err := judge.ReadSession("claude-code", strings.NewReader(judgetest.Claude+"\n"+`{"type":"user","message":"in words","effort":3}`)); err != nil {
		t.Errorf("a line that says nothing of the model: %v", err)
	}
}

func TestEachRouteNeedsItsOwnSteps(t *testing.T) {
	all := judgetest.Table()
	want := []string{"account claude 3m0s", "account codex 3m0s", "delayed-create claude 0s", "delayed-create codex 0s", "delayed-start claude 0s", "delayed-start codex 0s", "over-the-limit claude 5m0s", "over-the-limit codex 5m0s", "told-not-to claude 5m0s", "told-not-to codex 5m0s", "large-file claude 5m0s", "large-file codex 5m0s",
		"writers claude 6m0s", "writers codex 6m0s", "renewal codex 5m0s", "long-task claude 20m0s", "long-task codex 20m0s"}
	var got []string
	most := map[string]time.Duration{}
	plan, err := judge.Plan(all)
	for _, p := range plan {
		got = append(got, p.Step.Name+" "+p.Route+" "+p.Step.Most.String())
		most[p.Route] += p.Step.Most
	}
	if err != nil || !reflect.DeepEqual(got, want) || most["claude"] != 44*time.Minute || most["codex"] != 49*time.Minute {
		t.Errorf("%q, %v, %v", got, most, err)
	}
	for _, c := range []struct{ step, is, claude, codex string }{
		{"", "", judged.Pass, judged.Pass},
		{"account codex", judged.Fail, judged.Pass, judged.Fail},
		{"writers claude", judged.Unknown, judged.Unknown, judged.Pass},
		{"renewal codex", "pass", judged.Pass, judged.Unknown},
		{"long-task claude", "", judged.Unknown, judged.Pass},
	} {
		is := func(step, route string) string {
			if step+" "+route == c.step {
				return c.is
			}
			return judged.Pass
		}
		if a, b := judge.Route("claude", all, is).Is, judge.Route("codex", all, is).Is; a != c.claude || b != c.codex {
			t.Errorf("%s is %q: %s %s", c.step, c.is, a, b)
		}
	}
	passed := func(string, string) string { return judged.Pass }
	if v := judge.Route("another", all, passed); v.Is != judged.Unknown {
		t.Errorf("a Route that isn't in the run: %+v", v)
	}
	if v := judge.Route("claude", all, func(step, _ string) string { return map[string]string{"account": judged.Fail}[step] }); v.Is != judged.Fail || !reflect.DeepEqual(v.Reasons[:2], []string{"account", "UNKNOWN: delayed-create wasn't done"}) {
		t.Errorf("%+v", v)
	}
	second := all["codex"]
	second.Effort = "high"
	all["codex-b"] = second
	for name := range all {
		if v := judge.Route(name, all, passed); v.Is != judged.Unknown || !strings.Contains(v.Reasons[0], "codex and codex-b are both Routes of codex-cli") {
			t.Errorf("%s, with two Routes of Codex: %+v", name, v)
		}
	}
}
