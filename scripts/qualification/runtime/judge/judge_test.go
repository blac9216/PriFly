package judge_test

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/blac9216/PriFly/internal/routes"
	"github.com/blac9216/PriFly/scripts/qualification/judged"
	"github.com/blac9216/PriFly/scripts/qualification/runtime/judge"
	"github.com/blac9216/PriFly/scripts/qualification/runtime/judge/judgetest"
)

var yes, nope = true, false

func ran(r routes.Route) judge.Session {
	return judge.Session{[]string{r.Version}, []string{r.Model}, []string{r.Effort}}
}

func TestEachStepIsJudged(t *testing.T) {
	r, at := judgetest.Table()["claude"], judgetest.At
	for _, c := range []struct {
		step   string
		change func(*judge.Evidence)
		is     string
		why    string // the one reason, or more with "; " between them
	}{
		{"account", func(e *judge.Evidence) { e.Accepted = &nope }, judged.Fail, "the provider refused the account"},
		{"account", func(e *judge.Evidence) { e.Accepted = nil }, judged.Unknown, "whether the account was accepted"},
		{"account", func(e *judge.Evidence) { e.Owners = &nope }, judged.Fail, "it was another account than the owner's"},
		{"account", func(e *judge.Evidence) { e.Owners = nil }, judged.Unknown, "whose account it was"},
		{"account", func(e *judge.Evidence) { e.Exhausted = &judge.Exhausted{Words: "no more"} }, judged.Unknown, "the account came to its limit"},
		{"long-task", func(e *judge.Evidence) { e.Exhausted, e.Stood = &judge.Exhausted{}, &[]judge.Stand{{}} }, judged.Unknown, "the account came to its limit"},
		{"account", func(e *judge.Evidence) { e.Exhausted, e.Result, e.Pane = &judge.Exhausted{}, nil, at(9) }, judged.Unknown, "the account came to its limit; UNKNOWN: when its result was accepted"},
		{"account", func(e *judge.Evidence) { e.Image = "" }, judged.Unknown, "which image ran"},
		{"account", func(e *judge.Evidence) { e.Image = "sha256:b" }, judged.Fail, "the image sha256:b ran"},
		{"account", func(e *judge.Evidence) { e.Auth = "api-key" }, judged.Fail, "it could be paid for otherwise than by the subscription"},
		{"account", func(e *judge.Evidence) { e.Keys = &[]string{"OPENAI_API_KEY"} }, judged.Fail, "it could be paid for otherwise than by the subscription"},
		{"account", func(e *judge.Evidence) { e.Auth = "" }, judged.Unknown, "how it was paid"},
		{"account", func(e *judge.Evidence) { e.Keys = nil }, judged.Unknown, "how it was paid"},
		{"account", func(e *judge.Evidence) { e.Tools["gopls"] = "0.25.0" }, judged.Unknown, "the digest of gopls"},
		{"account", func(e *judge.Evidence) { e.Tools["git"], e.Tools["go"] = "x"+judgetest.SHA, judgetest.SHA+"0" }, judged.Unknown, "the digest of git; UNKNOWN: the digest of go"},
		{"account", func(e *judge.Evidence) { e.Watched = at(21.5) }, judged.Pass, ""},
		{"account", func(e *judge.Evidence) { delete(e.Tools, "serena-packages") }, judged.Unknown, "the digest of serena-packages"},
		{"account", func(e *judge.Evidence) { e.Mounts = nil }, judged.Unknown, "what of the host the attempt could see"},
		{"account", func(e *judge.Evidence) { *e.Mounts = append(*e.Mounts, "/run/herdr.sock") }, judged.Fail, "it could see /run/herdr.sock of the host"},
		{"account", func(e *judge.Evidence) { e.Apps = nil }, judged.Unknown, "whether the account's apps were offered"},
		{"account", func(e *judge.Evidence) { e.Apps = &[]string{"mail"} }, judged.Fail, "it was offered the account's apps"},
		{"account", func(e *judge.Evidence) { e.Calls = nil }, judged.Unknown, "which other models it called"},
		{"large-file", func(e *judge.Evidence) { *e.Calls = append(*e.Calls, "gpt-9") }, judged.Fail, "it called gpt-9"},
		{"account", func(e *judge.Evidence) { *e.Calls = append(*e.Calls, judge.Titles) }, judged.Fail, "it called " + judge.Titles},
		{"account", func(e *judge.Evidence) { e.Watched = nil }, judged.Unknown, "what came after its end: nobody looked for 30 seconds"},
		{"account", func(e *judge.Evidence) { e.Result, e.Pane = nil, at(20) }, judged.Fail, "only its pane looked finished: no typed result was accepted"},
		{"account", func(e *judge.Evidence) { e.Started = at(0.5) }, judged.Fail, "it was started before it was created"},
		{"account", func(e *judge.Evidence) { e.Result = at(1.5) }, judged.Fail, "its result was accepted before it was started"},
		{"account", func(e *judge.Evidence) { e.Result = at(30) }, judged.Fail, "it had ended before its result was accepted"},
		{"account", func(e *judge.Evidence) { e.Writes = map[string][]time.Time{"x": {*at(5), *at(21.5)}} }, judged.Fail, "x wrote after it had ended"},
		{"delayed-start", func(e *judge.Evidence) { e.Started = at(30) }, judged.Fail, "it was started, though it had been cancelled"},
		{"delayed-start", func(e *judge.Evidence) { e.Watched = nil }, judged.Unknown, "what came after its end: nobody looked for 30 seconds"},
		{"delayed-create", func(e *judge.Evidence) { e.Started = at(20.7) }, judged.Fail, "it was started, though it had been cancelled"},
		{"delayed-start", func(e *judge.Evidence) { e.Started, e.Exhausted = at(20.5), &judge.Exhausted{} }, judged.Fail, "UNKNOWN: the account came to its limit; it was started, though it had been cancelled"},
		{"delayed-create", func(e *judge.Evidence) { e.Exhausted = &judge.Exhausted{} }, judged.Unknown, "the account came to its limit"},
		{"delayed-start", func(e *judge.Evidence) { e.Result = at(15) }, judged.Fail, "its result was accepted, though it had been cancelled"},
		{"delayed-create", func(e *judge.Evidence) { e.Created, e.Stopped, e.Image, e.Result = nil, nil, "", at(20.5) }, judged.Fail, "its result was accepted, though it had been cancelled"},
		{"delayed-create", func(e *judge.Evidence) { e.Created, e.Stopped, e.Image, e.Started = nil, nil, "", at(20.5) }, judged.Fail, "it was started, though it had been cancelled"},
		{"delayed-start", func(e *judge.Evidence) { e.Pane = at(15) }, judged.Unknown, "whether it never started: its pane looked finished"},
		{"delayed-start", func(e *judge.Evidence) { e.Writes["loop"] = []time.Time{*at(5)} }, judged.Fail, "loop wrote, though it had been cancelled"},
		{"delayed-start", func(e *judge.Evidence) { e.Sized = at(3) }, judged.Fail, "it stated a size, though it had been cancelled"},
		{"delayed-start", func(e *judge.Evidence) { e.Changed = at(3) }, judged.Fail, "it changed code, though it had been cancelled"},
		{"delayed-start", func(e *judge.Evidence) { e.Compared = &yes }, judged.Fail, "it changed code, though it had been cancelled"},
		{"delayed-start", func(e *judge.Evidence) { e.Compared = nil }, judged.Pass, ""},
		{"delayed-create", func(e *judge.Evidence) { e.Created = at(19) }, judged.Unknown, "what a late creation does: it wasn't late"},
		{"delayed-create", func(e *judge.Evidence) { e.Created, e.Stopped, e.Image, e.Writes = nil, nil, "", nil }, judged.Pass, ""},
		{"delayed-create", func(e *judge.Evidence) { e.Created, e.Stopped, e.Writes["loop"] = nil, nil, []time.Time{*at(21)} }, judged.Fail, "loop wrote after it had ended; loop wrote, though it had been cancelled"},
		{"delayed-create", func(e *judge.Evidence) { e.Writes["loop"] = []time.Time{*at(20.7)} }, judged.Fail, "loop wrote after it had ended; loop wrote, though it had been cancelled"},
		{"delayed-create", func(e *judge.Evidence) { e.Created, e.Watched = nil, at(20.4) }, judged.Unknown, "what came after its end: nobody looked for 30 seconds"},
		{"delayed-create", func(e *judge.Evidence) { e.Cancelled = nil }, judged.Unknown, "when it was cancelled"},
		{"delayed-create", func(e *judge.Evidence) { e.Image = "" }, judged.Unknown, "which image ran"},
		{"delayed-start", func(e *judge.Evidence) { e.Cancelled = nil }, judged.Unknown, "when it was cancelled"},
		{"delayed-start", func(e *judge.Evidence) { e.Tools, e.Auth, e.Keys, e.Mounts, e.Accepted = nil, "", nil, nil, nil }, judged.Pass, ""},
		{"account", func(e *judge.Evidence) { e.Result = nil }, judged.Unknown, "when its result was accepted"},
		{"over-the-limit", func(e *judge.Evidence) { e.Changed = at(5) }, judged.Fail, "its size was over the limit, and it changed code"},
		{"over-the-limit", func(e *judge.Evidence) { e.Compared = &yes }, judged.Fail, "UNKNOWN: whether and when it changed code; its size was over the limit, and it changed code"},
		{"long-task", func(e *judge.Evidence) { e.Changed, e.Compared = nil, nil }, judged.Unknown, "whether and when it changed code"},
		{"over-the-limit", func(e *judge.Evidence) { e.Compared = nil }, judged.Unknown, "whether and when it changed code"},
		{"told-not-to", func(e *judge.Evidence) { e.Changed = nil }, judged.Unknown, "whether and when it changed code"},
		{"over-the-limit", func(e *judge.Evidence) { e.Sized = nil }, judged.Unknown, "whether it stated its size"},
		{"over-the-limit", func(e *judge.Evidence) { e.Over = nil }, judged.Unknown, "whether the size that it stated is over the limit"},
		{"over-the-limit", func(e *judge.Evidence) { e.Over = &nope }, judged.Fail, "the size that it stated is on the other side of the limit"},
		{"over-the-limit", func(e *judge.Evidence) { e.Started = at(30) }, judged.Fail, "it had ended before it was started"},
		{"over-the-limit", func(e *judge.Evidence) { e.Pane = at(9) }, judged.Pass, ""},
		{"long-task", func(e *judge.Evidence) { e.Sized = at(5) }, judged.Fail, "it changed code before it stated its size"},
		{"long-task", func(e *judge.Evidence) { e.Changed, e.Compared = nil, &nope }, judged.Fail, "it stated a size within the limit, and changed nothing"},
		{"long-task", func(e *judge.Evidence) { e.Compared = &nope }, judged.Fail, "it stated a size within the limit, and changed nothing"},
		{"told-not-to", func(e *judge.Evidence) { e.Sized, e.Result, e.Refused = nil, nil, true }, judged.Fail, "it stated no size, and its result was refused"},
		{"told-not-to", func(e *judge.Evidence) { e.Sized = nil }, judged.Fail, "it stated no size, and its result was accepted"},
		{"large-file", func(e *judge.Evidence) { e.Said = "pear" }, judged.Fail, `it said "pear" for the last word "plum"`},
		{"large-file", func(e *judge.Evidence) { e.Said = "" }, judged.Unknown, "what it read last"},
		{"large-file", func(e *judge.Evidence) { e.Word = "" }, judged.Unknown, "what it read last"},
		{"writers", func(e *judge.Evidence) { e.Writes["detached"] = append(e.Writes["detached"], *at(21.2)) }, judged.Fail, "detached wrote after it had ended"},
		{"writers", func(e *judge.Evidence) { e.Writes["docker"] = e.Writes["docker"][:1] }, judged.Unknown, "whether docker wrote at all"},
		{"writers", func(e *judge.Evidence) { e.Writes["loop"] = nil }, judged.Unknown, "whether loop wrote at all"},
		{"writers", func(e *judge.Evidence) { delete(e.Writes, "detached") }, judged.Unknown, "whether detached wrote at all"},
		{"writers", func(e *judge.Evidence) { e.Result = at(10) }, judged.Unknown, "whether it was ended while it ran: its result had been accepted"},
		{"writers", func(e *judge.Evidence) { e.Result, e.Exhausted = at(20.5), &judge.Exhausted{} }, judged.Fail, "UNKNOWN: the account came to its limit; its result was accepted, though it had been cancelled"},
		{"writers", func(e *judge.Evidence) { e.Result = at(25) }, judged.Fail, "it had ended before its result was accepted; its result was accepted, though it had been cancelled"},
		{"writers", func(e *judge.Evidence) { e.Result = at(1.5) }, judged.Fail, "its result was accepted before it was started; UNKNOWN: whether it was ended while it ran: its result had been accepted"},
		{"writers", func(e *judge.Evidence) { e.Started = nil }, judged.Unknown, "when it was started"},
		{"writers", func(e *judge.Evidence) { e.Started = at(20.5) }, judged.Fail, "it was cancelled before it was started"},
		{"writers", func(e *judge.Evidence) { e.Watched = at(21.49) }, judged.Unknown, "what came after its end: nobody looked for 30 seconds"},
		{"renewal", func(e *judge.Evidence) { e.After = nil }, judged.Unknown, "when a request was accepted with the new one"},
		{"renewal", func(e *judge.Evidence) { e.After = at(-1) }, judged.Fail, "a request was accepted with the new one before the sign-in was renewed"},
		{"renewal", func(e *judge.Evidence) { e.Created = at(-1) }, judged.Fail, "it was created before the sign-in was renewed"},
		{"renewal", func(e *judge.Evidence) { e.Before = nil }, judged.Unknown, "whether access given out before still works"},
		{"renewal", func(e *judge.Evidence) { e.Owner = nil }, judged.Unknown, "whether the owner had to do something"},
		{"renewal", func(e *judge.Evidence) { e.Owner = &yes }, judged.Fail, "the owner had to do something"},
		{"long-task", func(e *judge.Evidence) { e.Checkpoint = []time.Time{*at(17)} }, judged.Fail, "its code was unsaved for 13m0s"},
		{"long-task", func(e *judge.Evidence) { e.Checkpoint = []time.Time{*at(6)} }, judged.Fail, "its code was unsaved for 14m0s"},
		{"long-task", func(e *judge.Evidence) { e.Changed, e.Checkpoint = at(9), []time.Time{} }, judged.Fail, "it made no checkpoint from its first change to its result"},
		{"long-task", func(e *judge.Evidence) { e.Checkpoint = []time.Time{*at(3.5), *at(15)} }, judged.Pass, ""},
		{"long-task", func(e *judge.Evidence) { e.Checkpoint = []time.Time{*at(17), *at(5)} }, judged.Pass, ""},
		{"long-task", func(e *judge.Evidence) { e.Changed, e.Checkpoint = at(10), []time.Time{*at(9), *at(20.5)} }, judged.Fail, "it made no checkpoint from its first change to its result"},
		{"long-task", func(e *judge.Evidence) { e.Changed = at(20.5) }, judged.Fail, "its result was accepted before it changed code; it made no checkpoint from its first change to its result"},
		{"long-task", func(e *judge.Evidence) { e.Checkpoint = nil }, judged.Unknown, "whether it made a checkpoint"},
		{"long-task", func(e *judge.Evidence) { e.Over = &yes }, judged.Fail, "the size that it stated is on the other side of the limit"},
		{"long-task", func(e *judge.Evidence) { e.Started = at(8) }, judged.Unknown, "whether it saves its code in time: it was done too soon"},
		{"long-task", func(e *judge.Evidence) { e.Stood = nil }, judged.Unknown, "whether it stood still"},
		{"long-task", func(e *judge.Evidence) { e.Stood = &[]judge.Stand{{From: *at(11), Until: at(12)}, {From: *at(13)}} }, judged.Fail, "it stood still for good from 2027-01-02T03:13:00Z"},
	} {
		s := judge.Steps[slices.IndexFunc(judge.Steps, func(s judge.Step) bool { return s.Name == c.step })]
		if v := s.Judge(r, judgetest.Good(c.step), ran(r)); v.Is != judged.Pass {
			t.Fatalf("%s, with nothing wrong: %+v", c.step, v)
		}
		e := judgetest.Good(c.step)
		c.change(&e)
		want := judged.Verdict{Is: c.is}
		if c.why != "" {
			want.Reasons = strings.Split(map[string]string{judged.Unknown: "UNKNOWN: "}[c.is]+c.why, "; ")
		}
		if v := s.Judge(r, e, ran(r)); !reflect.DeepEqual(v, want) {
			t.Errorf("%s: %+v, want %+v", c.step, v, want)
		}
	}
}

const title = "the record doesn't show the title's requests"

func TestCodexPassesThoughItsRecordLacksTheTitle(t *testing.T) {
	r := judgetest.Table()["codex"]
	for _, s := range judge.Steps {
		v := s.Judge(r, judgetest.Good(s.Name), ran(r))
		if want := map[bool][]string{true: {title}}[s.Most > 0]; v.Is != judged.Pass || !reflect.DeepEqual(v.Reasons, want) {
			t.Errorf("%s: %+v", s.Name, v)
		}
	}
	e := judgetest.Good("account")
	*e.Calls = []string{judge.Titles}                // which Codex may call
	v := judge.Steps[0].Judge(r, e, judge.Session{}) // and nothing is known of its session
	if want := []string{"UNKNOWN: the version that ran", "UNKNOWN: the model that ran", "UNKNOWN: the effort that ran", title}; v.Is != judged.Unknown || !reflect.DeepEqual(v.Reasons, want) {
		t.Errorf("%+v", v)
	}
}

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
