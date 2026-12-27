package attempts

import (
	"crypto/sha256"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

const body = `{ "role": "owner", "n": 1e999999999, "n": 1.50 }` // passed on byte for byte

// message writes a correct message of kind k whose command ID is made from id.
func message(k Kind, id string) string {
	raw, _ := json.Marshal(Message{SchemaVersion: SchemaVersion, Kind: k, CommandID: "cmd_" + hexes(id), Identity: who, Body: json.RawMessage("0")})
	extra := map[Kind]string{Progress: `"number":1,`, Result: `"status":"completed",`}[k]
	return strings.Replace(string(raw), `"body":0`, extra+`"body":`+body, 1)
}

// attempt is one running attempt: its secret, its binding and what the caller remembers.
type attempt struct {
	*testing.T
	secret Secret
	b      Binding
	s      State
}

func start(t *testing.T) *attempt {
	secret, b := Bind(who, expiry, kinds...)
	return &attempt{t, secret, b, State{Now: expiry.Add(-time.Hour), Generation: who.Generation, Running: true}}
}

// send decides about raw, checks the answer, and remembers an accepted message as a caller
// would. want is an outcome, or the reason told, then the controller's if it is another.
func (a *attempt) send(raw, want string) Decision {
	a.Helper()
	d := Decide(a.b, a.secret.Bytes(), []byte(raw), a.s)
	hides(a.T, a.secret, d, d.Message)
	told, why, _ := strings.Cut(want, ": ")
	if why == "" {
		why = told
	}
	receipt := Receipt{Rejected, Reason(told)}
	if o := Outcome(want); o == Released || o == Unresolved {
		receipt, why = Receipt{Outcome: o}, ""
	}
	if d.Receipt != receipt || d.Why != Reason(why) || receipt.Reason != "" && (d.Message != nil || d.Ends) {
		a.Errorf("%.300s\n got %+v\nwant %s", raw, d, want)
	}
	if m := d.Message; m != nil {
		var sent Message
		if json.Unmarshal([]byte(raw), &sent); !reflect.DeepEqual(*m, sent) || d.Digest != sha256.Sum256([]byte(raw)) {
			a.Errorf("%.300s\nwas accepted as %+v", raw, d)
		}
		a.s.Progress = max(a.s.Progress, m.Number)
		a.s.Earlier = append(a.s.Earlier, Answer{m.CommandID, m.Kind, d.Digest, d.Receipt})
	}
	return d
}

func TestEachKind(t *testing.T) {
	for _, k := range kinds {
		a, want := start(t), map[bool]string{true: "unresolved", false: "released"}[k == Result]
		d := a.send(message(k, "01"), want)
		if m := d.Message; m == nil || m.Kind != k || m.Identity != who || string(m.Body) != body || (m.Status == "completed") != (k == Result) || d.Ends != (k == Result) {
			t.Fatalf("%s: got %+v", k, d)
		}
		if again := a.send(message(k, "01"), want); again.Message != nil || again.Ends {
			t.Errorf("%s: a resend was accepted as new", k)
		}
		a.send(message(k, "01")+" ", "command_conflict")
		a.send(message(kinds[(slices.Index(kinds, k)+1)%len(kinds)], "01"), "command_conflict") // another kind
		if k != Result {
			a.send(message(Blocker, "02"), "released") // nothing but a result ends the attempt
		}
		a.b.Allowed = []Kind{"other"}
		a.send(message(k, "03"), "not_allowed")
	}
}

func TestAuthenticationTellsNothing(t *testing.T) {
	for field, change := range boundFields {
		a := start(t)
		change(&a.b.Identity)
		a.s.Generation = a.b.Generation
		a.send(message(Result, "01"), "refused: "+string(field))
	}
	a := start(t)
	a.secret, _ = Bind(who, expiry, kinds...)
	a.send("not even JSON", "refused: secret")
}

func TestMalformed(t *testing.T) {
	result, progress, blocker := message(Result, "01"), message(Progress, "01"), message(Blocker, "01")
	edit := func(raw, old, new string) string {
		if strings.Count(raw, old) != 1 {
			t.Fatalf("%q is not in the message once", old)
		}
		return strings.Replace(raw, old, new, 1)
	}
	bad := []string{"", "null", "[]", edit(blocker, `"blocker"`, `"done"`), result + "{}", result[:len(result)-1],
		edit(progress, `"number":1,`, ""), edit(progress, `"number":1`, `"number":0`), edit(progress, `"number":1`, `"number":1e999999999`),
		edit(progress, `"number"`, `"status":"completed","number"`), edit(blocker, `"body"`, `"status":"completed","body"`),
		edit(blocker, `"body"`, `"number":1,"body"`), edit(result, `"body"`, `"number":1,"body"`)}
	for _, e := range [][2]string{{`"n": 1.50`, `"n": 01`}, {"owner", "\xff"}, {`"completed"`, `"done"`},
		{`"kind"`, `"Kind"`}, {`"revision"`, `"Revision"`}, {`"body"`, `"x":1e999999999,"body"`},
		{`"subject":{`, `"subject":{"x":1,`}, {`"tool"`, `"x":1,"tool"`}, // unknown, then repeated, inside an object
		{`"subject":{`, `"subject":{"r\u0065vision":3,`}, {`"tool"`, `"output":"` + hexes("0707") + `","tool"`},
		{`"cmd_`, `"command_`}, {hexes("01"), hexes("01") + "0"}, {`"att_`, `"run_`}, {hexes("a1"), hexes("a1") + "0"}, {hexes("b2"), hexes("b2") + "0"}, {`"wi_`, `"wi`}, {hexes("d4d4"), hexes("D4D4")},
		{hexes("e5e5"), "e5"}, {hexes("f6f6"), "f6"}, {hexes("0707"), "07"}, {`"schema_version":1`, `"schema_version":2`}, {`"generation":7`, `"generation":0`},
		{`"generation":7`, `"generation":7.0`}, {`"revision":3`, `"revision":0`}, {`"a role"`, `""`}, {`"a job/v1"`, `""`}} {
		bad = append(bad, edit(result, e[0], e[1]))
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal([]byte(result), &members); err != nil {
		t.Fatal(err)
	}
	for name, v := range members {
		bad = append(bad, "{"+`"`+name+`":`+string(v)+","+result[1:]) // twice, with one value
		without := map[string]json.RawMessage{}
		for n, v := range members {
			if n != name {
				without[n] = v
			}
		}
		raw, _ := json.Marshal(without)
		bad = append(bad, string(raw))
	}
	for _, name := range []string{"expires", "allowed", "secret", "actor"} {
		bad = append(bad, `{"`+name+`":1,`+result[1:])
	}
	for _, raw := range bad {
		start(t).send(raw, "malformed")
	}
	full := result + strings.Repeat(" ", MaxMessageBytes-len(result))
	start(t).send(full, "unresolved")
	start(t).send(full+" ", "too_large")
}

func TestResendsAndSecondResults(t *testing.T) {
	a, first := start(t), message(Result, "01")
	a.send(first, "unresolved")
	incomplete := strings.Replace(first, `"completed"`, `"incomplete"`, 1)
	others := []string{incomplete, strings.Replace(first, `"n": 1.50`, `"n": 1.5`, 1), strings.Replace(first, ":", ": ", 1)}
	every := func(want string) { // each kind, as a new message
		for _, k := range kinds {
			a.send(message(k, "02"), want)
		}
	}
	for _, answer := range []string{"unresolved", "released"} {
		a.s.Earlier[0].Receipt.Outcome = Outcome(answer)
		a.s.Now, a.s.Running = expiry.Add(-1), true
		a.send(first, answer)
		for _, other := range others {
			a.send(other, "command_conflict")
		}
		every("already_ended")
		a.s.Now = expiry
		a.send(first, answer)
		every("expired")
		a.s.Now, a.s.Running = expiry.Add(-1), false
		a.send(first, answer)
		every("not_running")
	}
	for _, current := range []int64{who.Generation + 1, who.Generation - 1} {
		a.s.Generation = current
		a.send(first, "refused: current_generation")
	}

	a = start(t) // an earlier result that was itself rejected ends nothing
	a.s.Earlier = []Answer{{"cmd_" + hexes("02"), Result, [32]byte{}, Receipt{Rejected, Expired}}}
	a.send(incomplete, "unresolved")
	a.send(message(Result, "03"), "already_ended")
	a.s.Earlier = append(a.s.Earlier, Answer{"cmd_" + hexes("04"), Progress, [32]byte{}, Receipt{Outcome: Released}})
	a.send(message(Result, "03"), "already_ended") // whatever was accepted after the result
	a.s.Earlier[1].Receipt = Receipt{Rejected, Expired}
	a.send(incomplete, "expired") // a remembered rejection is the answer too
}

func TestProgressMustIncrease(t *testing.T) {
	a := start(t)
	for i, want := range []string{"released", "released", "old_progress", "old_progress"} {
		raw := message(Progress, string("1234"[i])+"0")
		a.send(strings.Replace(raw, `"number":1`, `"number":`+string("1323"[i]), 1), want)
	}
}
