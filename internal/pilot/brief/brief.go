package brief

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/blac9216/PriFly/internal/attention"
	"github.com/blac9216/PriFly/internal/packets"
	"github.com/blac9216/PriFly/internal/query"
)

// Session is what a Pilot is started for.
type Session struct {
	ID, Factory, Initiative, Socket string
	Left                            string // of its requests and its time, in words
	Waits                           Waits
}

const permissions = `You may read published records, note what you or the owner noticed (an observation) and end such a note with a reason, note that a question isn't clear, and put a question in better words. Nothing else is yours.
You can't release or approve anything, accept a risk, answer for the owner, cancel or retry work, upgrade PriFly, take over from another machine, or reach a Worker, GitHub or another service. For each of them, tell the owner the exact "prifly" command that they type themselves, outside this session.`

// For puts together what a Pilot is told, all of it from one published state. The same state and session give the same bytes.
func For(ctx context.Context, from Asker, of Session) (m packets.Manifest, err error) {
	err = together(ctx, from, func(s *state) (err error) {
		m, err = s.brief(ctx, of)
		return err
	})
	return m, err
}

func (s *state) brief(ctx context.Context, of Session) (packets.Manifest, error) {
	given := map[string]packets.Input{
		"identity.session": text(of.ID), "identity.factory": text(of.Factory),
		"authority.permissions":   text(permissions + "\nThis session works for the Initiative " + of.Initiative + ". " + of.Left),
		"inputs.intake":           {Empty: "PriFly saves no intake yet: plans come as reviewed bundles"},
		"inputs.project_baseline": {Empty: "nothing reads it for you yet: ask the owner if a question needs it"},
		"inputs.review_package":   {Empty: "no package is attached: the owner names one"},
		"inputs.owner_action":     {Empty: "only the owner prepares and confirms one. Those that questions name are in inputs.attention.owner_actions"},
	}
	tools(given, of.Socket)
	var stands []packets.Reference
	for _, l := range []struct {
		family, kind string
		states       []string
	}{{"work", "work_item", []string{"PROPOSED", "READY", "IMPLEMENTING", "IN_REVIEW", "ACCEPTED", "MERGE_PENDING"}}, {"attempt", "worker_attempt", []string{"ADMITTED", "RUNNING", "DRAINING"}},
		{"validation", "validation_target", []string{"PENDING_VALIDATION", "VALIDATION_FAILED"}}} {
		rows, err := s.list(ctx, l.kind, l.states...)
		if err != nil {
			return packets.Manifest{}, err
		}
		lines := []string{}
		for _, r := range rows {
			b, _ := json.Marshal(r)
			lines = append(lines, string(b))
		}
		stands = append(stands, s.attach(l.kind+" in the states "+strings.Join(l.states, ", "), l.family+" list", s.sequence, fit(lines, "prifly "+l.family+" list "+of.Socket)))
	}
	given["inputs.orientation"] = refs(stands...)
	if err := s.questions(ctx, given, of); err != nil {
		return packets.Manifest{}, err
	}
	return packets.BuildForPilot(ctx, packets.Assignment{Given: given, Limit: 20 * limit})
}

var urgencies = []string{"BLOCKING", "ACTION_REQUIRED", "REVIEW_WHEN_CONVENIENT", "INFORMATIONAL"}

// questions gives every open question, the most urgent and then the oldest first.
func (s *state) questions(ctx context.Context, given map[string]packets.Input, of Session) error {
	open, err := s.list(ctx, "attention_item", "OPEN")
	if err != nil {
		return err
	}
	slices.SortStableFunc(open, func(a, b query.Row) int {
		return cmp.Or(cmp.Compare(slices.Index(urgencies, a.Urgency), slices.Index(urgencies, b.Urgency)), a.Raised.Compare(*b.Raised), cmp.Compare(a.ID, b.ID))
	})
	var asked, actions []packets.Reference
	var all, waits, ages []string
	size, show := 0, "prifly attention show "+of.Socket+" "
	for _, row := range open {
		a, err := s.Ask(ctx, query.Ask{Kind: "attention_item", ID: row.ID})
		if err != nil {
			return err
		}
		waits = append(waits, row.ID+": "+of.Waits.say(a))
		ages = append(ages, row.ID+": open since "+row.Raised.UTC().Format(time.RFC3339))
		line := row.ID + " " + row.Urgency
		if size+quoted(a.Record) > limit {
			all = append(all, line+", too long for here, with its Owner Action if it has one: "+show+row.ID)
			continue
		}
		size += quoted(a.Record)
		all = append(all, line)
		asked = append(asked, s.attach("attention_item", row.ID, row.Revision, a.Record))
		var i struct {
			Action *attention.Action `json:"owner_action"`
		}
		if err := json.Unmarshal(a.Record, &i); err != nil {
			return err
		}
		if i.Action != nil {
			b, _ := json.Marshal(i.Action)
			actions = append(actions, s.attach("owner_action", row.ID+" owner_action", row.Revision, b))
		}
	}
	fill := func(name, empty string, in packets.Input) {
		if in.Text == "" && in.References == nil {
			in = packets.Input{Empty: empty}
		}
		given["inputs.attention"+name] = in
	}
	none := "no question is open"
	for _, name := range []string{"", ".waiting_work", ".age"} {
		fill(name, none, packets.Input{})
	}
	if len(open) > 0 {
		fill("", "", refs(s.attach("open questions, the most urgent first", "attention list", s.sequence, fit(all, "prifly attention list --state OPEN "+of.Socket))))
		fill(".waiting_work", "", text(string(fit(waits, show+"ID"))))
		fill(".age", "", text(string(fit(ages, show+"ID"))))
		none = "every open question is too long for here: inputs.attention names them"
	}
	fill(".question", none, packets.Input{References: asked})
	fill(".owner_actions", "no question that is shown here has one", packets.Input{References: actions})
	return nil
}

// tools says what Pilot can call, and for what else there is a command of the owner's.
func tools(given map[string]packets.Input, socket string) {
	const usage = "prifly without an argument lists every form"
	fixed := &state{}
	for _, t := range [][5]string{
		{"ask", "query", "reads one record or a list: work, attempt, attention or validation", "none", "prifly attention show " + socket + " ID"},
		{"look", "orientation", "shows where everything stands now", "none", "prifly work list " + socket},
		{"say", "status", "saves words about a question under your name", "it changes nothing else", "prifly attention not-clear " + socket + " ID REVISION WHAT. Also end, for an observation, and reword and observe, which read JSON"},
	} {
		for field, says := range map[string]string{"category": t[1], "exposed_name": "prifly", "need": "required", "purpose": t[2], "effects": t[3], "invocation": t[4], "errors": "a refusal says why, and asking the same again changes nothing"} {
			given["tools."+t[0]+"."+field] = text(says)
		}
		for _, way := range []string{"input", "output"} {
			given["tools."+t[0]+"."+way] = refs(fixed.attach("usage", t[0]+" "+way, 1, []byte(usage)))
		}
	}
	for kind, why := range map[string]string{"intake_write": "", "work_request": "", "action_preparation": "", "session_registration": "PriFly registered this session before it started"} {
		tool := "tools.no_" + kind
		given[tool+".category"], given[tool+".purpose"], given[tool+".unavailable"] = text(kind), text("none"), packets.Input{Empty: cmp.Or(why, "the owner does this with the prifly command")}
	}
	for _, report := range []string{"registration", "orientation", "status"} {
		io := "io." + report
		given[io+".schema"], given[io+".example"] = refs(fixed.attach("format", io+".schema", 1, []byte("One line of text"))), refs(fixed.attach("example", io+".example", 1, []byte("prifly attention list --state OPEN "+socket)))
		given[io+".destination"], given[io+".receipt"] = text("say"), text("the command's own answer")
	}
}
