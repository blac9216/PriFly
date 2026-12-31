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
	"strings"

	"github.com/blac9216/PriFly/internal/bundle"
	"github.com/blac9216/PriFly/internal/gittransport"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
)

const maxSettings = 256 << 10 // bytes

// Registrar reads the owner's settings files for projects.
type Registrar struct {
	Repository string // "owner/name", the one that Factory works in
	// Scan fails if there is a secret in a text, or if it can't be checked: (*gittransport.Copy).Text.
	Scan func(ctx context.Context, text string) error
}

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
type refusal struct {
	reason, detail, next string
	tell, fact           string // the template that tells the owner, and its fact. Without one, a record of its own tells it
}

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
	return &refusal{reason: "INVALID_CONTENT", detail: all, next: "correct the settings file, and give it again"}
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
