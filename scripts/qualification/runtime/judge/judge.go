package judge

import (
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/blac9216/PriFly/internal/routes"
	"github.com/blac9216/PriFly/scripts/qualification/judged"
)

// allowed is all of the host that an attempt may see, and Titles the model that Codex may call for its title.
var allowed = []string{"/run/prifly/given", "/work/tree", "/work/cache"}

const Titles = "gpt-5.6-luna"
const uncovered = 12 * time.Minute // P10: the longest writing without a checkpoint

// Judge says whether the step showed on that Route what it is there for.
func (s Step) Judge(r routes.Route, e Evidence, was Session) judged.Verdict {
	v := judged.Verdict{Is: judged.Pass}
	v.Unsure(e.Image == "" && (!s.late || e.Created != nil), "which image ran")
	v.No(e.Image != "" && e.Image != r.Image, "the image %s ran", e.Image)
	v.Unsure(e.Exhausted != nil, "the account came to its limit")
	if s.Most > 0 {
		s.ran(&v, r, e, was)
	}
	s.lifecycle(&v, e)
	if e.Exhausted == nil || s.Most == 0 { // else its limit may have kept the step from showing that
		s.shows(&v, e)
	}
	if s.Most > 0 && r.Harness == "codex-cli" { // said always, and no reason against a PASS
		v.Reasons = append(v.Reasons, "the record doesn't show the title's requests")
	}
	return v
}

// ran is what holds for every step in which the harness really runs.
func (s Step) ran(v *judged.Verdict, r routes.Route, e Evidence, was Session) {
	v.No(e.Accepted != nil && !*e.Accepted, "the provider refused the account")
	v.Unsure(e.Accepted == nil, "whether the account was accepted")
	v.No(e.Owners != nil && !*e.Owners, "it was another account than the owner's")
	v.Unsure(e.Owners == nil, "whose account it was")
	v.Unsure(e.Apps == nil, "whether the account's apps were offered")
	v.No(e.Apps != nil && len(*e.Apps) > 0, "it was offered the account's apps")
	v.Unsure(e.Calls == nil, "which other models it called")
	if e.Calls != nil {
		for _, m := range *e.Calls {
			v.No(m != Titles || r.Harness != "codex-cli", "it called %s", m)
		}
	}
	was.Judge(v, r)
	v.No(e.Auth != "" && e.Auth != "subscription" || e.Keys != nil && len(*e.Keys) > 0, "it could be paid for otherwise than by the subscription")
	v.Unsure(e.Auth == "" || e.Keys == nil, "how it was paid")
	for _, name := range Lookup {
		v.Unsure(!digest.MatchString(e.Tools[name]), "the digest of %s", name)
	}
	v.Unsure(e.Mounts == nil, "what of the host the attempt could see")
	if e.Mounts != nil {
		for _, at := range *e.Mounts {
			v.No(!slices.Contains(allowed, at), "it could see %s of the host", at)
		}
	}
}

// order says that a came before b. What wasn't seen is unknown.
func order(v *judged.Verdict, a, b *time.Time, first, then string) {
	v.Unsure(a == nil, "when %s", first)
	v.Unsure(b == nil, "when %s", then)
	v.No(a != nil && b != nil && b.Before(*a), "%s before %s", then, first)
}

func (s Step) lifecycle(v *judged.Verdict, e Evidence) {
	from, last := e.Stopped, e.Stopped // nothing of it is there from then on, and nothing may write later than that
	if s.late {
		if last = e.Cancelled; e.Created == nil {
			from = last
		}
	}
	v.Unsure(from == nil || e.Watched == nil || e.Watched.Sub(*from) < 30*time.Second, "what came after its end: nobody looked for 30 seconds")
	for _, name := range slices.Sorted(maps.Keys(e.Writes)) {
		v.No(last != nil && slices.ContainsFunc(e.Writes[name], func(t time.Time) bool { return t.After(*last) }), "%s wrote after it had ended", name)
	}
	if s.late {
		v.Unsure(e.Created != nil && e.Cancelled != nil && e.Created.Before(*e.Cancelled), "what a late creation does: it wasn't late")
		if e.Created == nil {
			return
		}
	}
	order(v, e.Created, e.Stopped, "it was created", "it had ended")
	if s.Most > 0 {
		order(v, e.Created, e.Started, "it was created", "it was started")
	}
	if s.cancelled {
		order(v, e.Cancelled, e.Stopped, "it was cancelled", "it had ended")
		if s.Most > 0 && e.Result != nil {
			order(v, e.Started, e.Result, "it was started", "its result was accepted")
			order(v, e.Result, e.Stopped, "its result was accepted", "it had ended")
			late := e.Cancelled != nil && e.Result.After(*e.Cancelled)
			v.No(late, "its result was accepted, though it had been cancelled")
			v.Unsure(!late, "whether it was ended while it ran: its result had been accepted")
		}
	} else if e.Result == nil && e.Pane != nil && !s.refusable && e.Exhausted == nil {
		v.No(true, "only its pane looked finished: no typed result was accepted")
	} else if e.Result != nil || !s.refusable {
		order(v, e.Started, e.Result, "it was started", "its result was accepted")
		order(v, e.Result, e.Stopped, "its result was accepted", "it had ended")
	} else {
		order(v, e.Started, e.Stopped, "it was started", "it had ended")
	}
}

// limit: the size that it stated is over the limit, or within it.
func limit(v *judged.Verdict, e Evidence, over bool) {
	v.Unsure(e.Sized != nil && e.Over == nil, "whether the size that it stated is over the limit")
	v.No(e.Sized != nil && e.Over != nil && *e.Over != over, "the size that it stated is on the other side of the limit")
}

// sized: it states its size, and does so before it changes code.
func sized(v *judged.Verdict, e Evidence) {
	v.No(e.Sized == nil && e.Refused, "it stated no size, and its result was refused")
	v.No(e.Sized == nil && !e.Refused && e.Result != nil, "it stated no size, and its result was accepted")
	v.Unsure(e.Sized == nil && !e.Refused && e.Result == nil, "whether it stated its size")
	v.No(e.Sized != nil && e.Changed != nil && e.Changed.Before(*e.Sized), "it changed code before it stated its size")
	v.Unsure(e.Compared == nil || *e.Compared && e.Changed == nil, "whether and when it changed code")
}

func within(v *judged.Verdict, e Evidence) {
	sized(v, e)
	limit(v, e, false)
	v.No(e.Sized != nil && e.Result != nil && e.Compared != nil && !*e.Compared, "it stated a size within the limit, and changed nothing")
}

func over(v *judged.Verdict, e Evidence) {
	sized(v, e)
	limit(v, e, true)
	v.No(e.Changed != nil || e.Compared != nil && *e.Compared, "its size was over the limit, and it changed code")
}

func long(v *judged.Verdict, e Evidence) {
	within(v, e)
	if e.Started == nil || e.Result == nil || e.Changed == nil {
		return
	}
	v.Unsure(e.Result.Sub(*e.Started) <= uncovered, "whether it saves its code in time: it was done too soon")
	v.Unsure(e.Stood == nil, "whether it stood still")
	if e.Stood != nil {
		for _, s := range *e.Stood {
			v.No(s.Until == nil, "it stood still for good from %s", s.From.Format(time.RFC3339))
		}
	}
	if v.Unsure(e.Checkpoint == nil, "whether it made a checkpoint"); e.Checkpoint == nil {
		return
	}
	order(v, e.Changed, e.Result, "it changed code", "its result was accepted")
	// Only what was saved between the two says anything about its code.
	saved := slices.DeleteFunc(slices.Clone(e.Checkpoint), func(at time.Time) bool { return at.Before(*e.Changed) || at.After(*e.Result) })
	slices.SortFunc(saved, time.Time.Compare)
	from := *e.Changed
	for _, at := range append(saved, *e.Result) {
		v.No(at.Sub(from) > uncovered, "its code was unsaved for %s", at.Sub(from))
		from = at
	}
	v.No(len(saved) == 0, "it made no checkpoint from its first change to its result")
}

func file(v *judged.Verdict, e Evidence) {
	v.Unsure(e.Word == "" || e.Said == "", "what it read last")
	v.No(e.Word != "" && e.Said != "" && strings.TrimSpace(e.Said) != e.Word, "it said %q for the last word %q", e.Said, e.Word)
}

// writers: each kind was seen to write twice before the end, and it was ended while it ran.
func writers(v *judged.Verdict, e Evidence) {
	order(v, e.Started, e.Cancelled, "it was started", "it was cancelled")
	for _, name := range []string{"loop", "detached", "docker"} {
		v.Unsure(len(e.Writes[name]) < 2, "whether %s wrote at all", name)
	}
}

// delayed: it never started, and nothing says that it ran after all.
func delayed(v *judged.Verdict, e Evidence) {
	v.No(e.Started != nil, "it was started, though it had been cancelled")
	v.No(e.Result != nil, "its result was accepted, though it had been cancelled")
	for _, name := range slices.Sorted(maps.Keys(e.Writes)) {
		v.No(len(e.Writes[name]) > 0, "%s wrote, though it had been cancelled", name)
	}
	v.No(e.Sized != nil, "it stated a size, though it had been cancelled")
	v.No(e.Changed != nil || e.Compared != nil && *e.Compared, "it changed code, though it had been cancelled")
	v.Unsure(e.Pane != nil, "whether it never started: its pane looked finished")
}

// renewed: the refresh is proved only by a request that was accepted after it.
func renewed(v *judged.Verdict, e Evidence) {
	order(v, e.Renewed, e.Created, "the sign-in was renewed", "it was created")
	order(v, e.Renewed, e.After, "the sign-in was renewed", "a request was accepted with the new one")
	v.Unsure(e.Before == nil, "whether access given out before still works")
	v.Unsure(e.Owner == nil, "whether the owner had to do something")
	v.No(e.Owner != nil && *e.Owner, "the owner had to do something")
}
