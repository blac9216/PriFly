package admission

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/blac9216/PriFly/internal/bundle"
	"github.com/blac9216/PriFly/internal/gittransport"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/query"
	"github.com/blac9216/PriFly/internal/store"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
)

// RegisterType is the command type that saves a project with its repository and its policy.
const RegisterType = "project.register"

const maxSettings = 256 << 10 // bytes

// Registrar saves the owner's projects. It releases and starts nothing. Only the owner's own door may reach it.
type Registrar struct {
	Lane       *publication.Lane
	Published  *query.Snapshot
	Repository string // "owner/name", the one that Factory works in
	// Scan fails if there is a secret in a text, or if it can't be checked: (*gittransport.Copy).Text.
	Scan func(ctx context.Context, text string) error
}

// Shown is what the owner is shown of a file, and what they type to confirm it.
type Shown struct{ Text, Digest, Phrase string }

// settings are what the owner's file says of a project.
type settings struct {
	Name          string
	Boundary      string `json:"system_boundary"`
	Owner         string
	Repositories  []repository
	Policy        string
	Documentation []string
	Routes        []string
	Standards     []string
	Places        []string `json:"validation_places"`
	digest        string   // of the file
}

type repository struct {
	Name   string // "owner/name"
	Branch string `json:"target_branch"`
}

//go:embed settings.1.json
var settingsFile []byte

var settingsSchema = func() *jsonschema.Schema {
	c := jsonschema.NewCompiler()
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(settingsFile))
	if err = errors.Join(err, c.AddResource("settings.json", doc)); err != nil {
		panic(err)
	}
	return c.MustCompile("settings.json")
}()

// noBranch finds what Git allows in no branch's name, of the names that the schema lets pass.
var noBranch = regexp.MustCompile(`\.\.|//|/\.|\.lock(/|$)|[./]$|^HEAD$`)

// refusal is why something that is asked for can't be done. Callers find it with Refused.
type refusal struct{ reason, detail, next string }

func (r *refusal) Error() string { return r.detail }

// Refused says why err is a refusal and what helps, or that it is none.
func Refused(err error) (why, next string, is bool) {
	var r *refusal
	if !errors.As(err, &r) {
		return "", "", false
	}
	return r.detail, r.next, true
}

// unfit refuses a file, with everything that is wrong with it. A wrong value can be as long as the file, so a long fault
// loses its middle: it begins with the place and ends with the reason. If there are too many, it says how many aren't named.
func unfit(faults ...string) error {
	all := fmt.Sprintf("%d faults: ", len(faults))
	for i, one := range faults {
		if len(one) > 320 {
			one = strings.ToValidUTF8(one[:160], "") + "...(shortened)..." + strings.ToValidUTF8(one[len(one)-140:], "")
		}
		if len(all)+len(one) > 4096 {
			all += fmt.Sprintf("; and %d more", len(faults)-i)
			break
		} else if i > 0 {
			all += "; "
		}
		all += one
	}
	return &refusal{"INVALID_CONTENT", all, "correct the settings file, and give it again"}
}

// read reads a file, and says what is wrong with it alone. A secret in it is refused before anything can repeat it.
func (r *Registrar) read(ctx context.Context, file []byte, actor string) (s settings, faults []string, err error) {
	if len(file) > maxSettings {
		return s, nil, unfit(fmt.Sprintf("the file is over %d bytes", maxSettings))
	}
	var texts strings.Builder
	texts.Write(file)
	d := json.NewDecoder(bytes.NewReader(file))
	d.UseNumber() // a number that is too large ends nothing
	for one, err := d.Token(); err == nil; one, err = d.Token() {
		if text, ok := one.(string); ok { // as it is saved, without JSON's escapes
			texts.WriteString("\n\n" + text)
		}
	}
	if err := r.Scan(ctx, texts.String()); errors.Is(err, gittransport.ErrRefused) {
		return s, nil, unfit("there is a secret in it, or what looks like one: " + err.Error())
	} else if err != nil {
		return s, nil, fmt.Errorf("the file couldn't be checked for secrets: %w", err)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(file))
	if err != nil {
		return s, nil, unfit("it is no JSON: " + err.Error())
	}
	for _, one := range bundle.Faults(file) { // a member given twice, and text that would be read as another
		faults = append(faults, one.String())
	}
	var invalid *jsonschema.ValidationError
	if errors.As(settingsSchema.Validate(doc), &invalid) {
		for _, one := range invalid.BasicOutput().Errors {
			switch is := one.Error.Kind.(type) {
			case *kind.Group: // it only says that others follow
			case *kind.AdditionalProperties: // a fault for each, or a long one could hide the next
				for _, name := range is.Properties {
					faults = append(faults, strings.TrimSpace(one.InstanceLocation+" the member "+bundle.Quote(name)+" isn't allowed"))
				}
			default:
				faults = append(faults, strings.TrimSpace(one.InstanceLocation+" "+one.Error.String()))
			}
		}
		slices.Sort(faults) // the same file has the same answer
	}
	_ = json.Unmarshal(file, &s) // what has another form is a fault already, and empty here
	add := func(is bool, format string, args ...any) {
		if is {
			faults = append(faults, fmt.Sprintf(format, args...))
		}
	}
	add(s.Owner != "" && s.Owner != actor, "/owner is %s, and only %s can be the owner here", bundle.Quote(s.Owner), actor)
	add(len(s.Repositories) > 1, "/repositories has %d, and a project with more than one isn't supported yet", len(s.Repositories))
	for _, one := range s.Repositories {
		add(one.Name != "" && !strings.EqualFold(one.Name, r.Repository), "/repositories has %s, and Factory's settings name %s", bundle.Quote(one.Name), r.Repository)
		add(noBranch.MatchString(one.Branch), "/repositories has the target branch %s, which Git can't have", bundle.Quote(one.Branch))
	}
	for _, path := range s.Documentation {
		add(path != "" && !fs.ValidPath(path), "/documentation has %s, which is no path inside the repository", bundle.Quote(path))
	}
	add(len(s.Standards) > 0, "/standards names one, and Factory can't store any yet")
	add(len(s.Places) > 0, "/validation_places names one, and Factory can't store any yet")
	s.digest = fmt.Sprintf("%x", sha256.Sum256(file))
	return s, faults, nil
}

// members are the settings as the owner is shown them: a name, and its lines.
func (s settings) members() [][]string {
	return [][]string{{"Name", strconv.QuoteToASCII(s.Name)}, append([]string{"Boundary"}, quoted(strings.Split(s.Boundary, "\n"))...), {"Owner", s.Owner}, {"Repository", s.Repositories[0].Name + " at GitHub, with no right there"},
		{"Target branch", s.Repositories[0].Branch}, append([]string{"Documentation"}, either(quoted(s.Documentation), "none")...),
		append([]string{"Routes"}, either(s.Routes, "none, so no worker can start")...), append([]string{"Policy"}, quoted(strings.Split(s.Policy, "\n"))...)}
}

func either(lines []string, none string) []string {
	if len(lines) == 0 {
		return []string{none}
	}
	return lines
}

// quoted shows each line whole, however long it is. bundle.Quote cuts it.
func quoted(lines []string) (out []string) {
	for _, one := range lines {
		out = append(out, strconv.QuoteToASCII(one))
	}
	return out
}

// work is what saving the settings writes, as things are in v, and what the owner is shown of it.
func (r *Registrar) work(ctx context.Context, v *store.View, s settings, faults []string) (w store.Write, shown Shown, err error) {
	faults = slices.Clone(faults)
	known, err := v.Repositories(ctx)
	if err != nil {
		return w, shown, err
	}
	for _, b := range known {
		var one struct {
			Project    struct{ ID string }
			Owner      string `json:"owner_name"`
			Repository string `json:"repository_name"`
		}
		if err := json.Unmarshal(b, &one); err != nil {
			return w, shown, err
		}
		if name := one.Owner + "/" + one.Repository; slices.ContainsFunc(s.Repositories, func(r repository) bool { return strings.EqualFold(r.Name, name) }) {
			faults = append(faults, fmt.Sprintf("the repository %s belongs to %s already, and a project can't be changed yet", name, one.Project.ID))
		}
	}
	if len(faults) > 0 {
		return w, shown, unfit(faults...)
	}
	var b strings.Builder
	for _, m := range s.members() {
		for i, value := range m[1:] {
			fmt.Fprintf(&b, "%-15s%s\n", map[bool]string{true: m[0] + ":"}[i == 0], value)
		}
	}
	fmt.Fprintf(&b, "%-15sSHA-256 %s\nThis registers a new project. It releases nothing and starts nothing.\n", "The file:", s.digest)
	return s.records(), Shown{b.String(), fmt.Sprintf("%x", sha256.Sum256([]byte(b.String()))), s.Name}, nil
}

// records are the settings as a new project, with its repository and its policy.
func (s settings) records() (w store.Write) {
	project, repository, policy := newID("prj"), newID("repo"), newID("pol")
	owner, name, _ := strings.Cut(s.Repositories[0].Name, "/")
	documentation, routes := []any{}, []any{}
	for _, path := range s.Documentation {
		documentation = append(documentation, object{"repository": named("repository", repository), "path": path})
	}
	for _, id := range s.Routes {
		routes = append(routes, named("route", id))
	}
	w.Records = []map[string]any{
		{"kind": "project", "schema_version": 1, "id": project, "revision": 1, "name": s.Name, "system_boundary": s.Boundary, "owner": named("actor", s.Owner), "allowed_routes": routes,
			"baseline_policy": exact(store.Ref{Kind: "policy", ID: policy, Revision: 1}), "documentation_locations": documentation, "validation_environments": []any{}, "standards_profiles": []any{}},
		{"kind": "repository", "schema_version": 1, "id": repository, "revision": 1, "project": named("project", project), "provider": "github", "owner_name": owner, "repository_name": name,
			"default_target_branch": s.Repositories[0].Branch, "capabilities": []any{}},
		{"kind": "policy", "schema_version": 1, "id": policy, "revision": 1, "project": named("project", project), "statement": s.Policy}}
	for _, rec := range w.Records {
		if kind := text(rec["kind"]); store.NeedsEvent(kind) {
			w.Events = append(w.Events, store.Event{ID: newID("evt"), Type: kind + ".registered", TypeVersion: 1, Subject: store.Ref{Kind: kind, ID: text(rec["id"]), Revision: 1}})
		}
	}
	return w
}

// refused saves a refusal, and passes on any other error.
func refused(c store.Command, err error) (store.Write, error) {
	var r *refusal
	if !errors.As(err, &r) {
		return store.Write{}, err
	}
	return store.Write{Rejected: &store.Rejection{Reason: r.reason, Detail: r.detail, NextAction: r.next},
		Events: []store.Event{{ID: newID("evt"), Type: c.Type + ".refused", TypeVersion: 1, Subject: store.Ref{Kind: "command_result", ID: c.ID, Revision: 1}}}}, nil
}

// Show is what Register would save of a file. It saves nothing.
func (r *Registrar) Show(ctx context.Context, actor string, file []byte) (shown Shown, err error) {
	s, faults, err := r.read(ctx, file, actor)
	if err != nil {
		return shown, err
	}
	return shown, r.Published.Read(func(v *store.View) error {
		_, shown, err = r.work(ctx, v, s, faults)
		return err
	})
}

// Register saves the project that the file describes. digest is of what the owner was shown, and typed is what they
// typed. The same command with the same file gives the first answer, also without those two.
func (r *Registrar) Register(ctx context.Context, c store.Command, file []byte, digest, typed string) (publication.Answer, error) {
	s, faults, err := r.read(ctx, file, c.Actor)
	if err != nil {
		return publication.Answer{}, err
	}
	c.Type, c.TypeVersion, c.RequestDigest = RegisterType, 1, s.digest
	return r.Lane.Submit(ctx, c, func(v *store.View) (store.Write, error) {
		w, shown, err := r.work(ctx, v, s, faults)
		if err == nil && (digest != shown.Digest || typed != shown.Phrase) {
			err = &refusal{reason: "STALE_REVISION", detail: "this isn't confirmed as it is shown now", next: "give the file again, and read what it shows then"}
		}
		if err != nil {
			return refused(c, err)
		}
		return w, nil
	})
}
