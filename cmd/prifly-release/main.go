// Command prifly-release makes a release of PriFly out of images that were built. build/release.sh
// runs it. It is no part of a release.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/blac9216/PriFly/internal/release"
	"github.com/blac9216/PriFly/internal/store"
)

const usage = `usage: prifly-release make -commit COMMIT -images DIR -files DIR -tool NAME=VERSION... NEW_DIR

make takes an OCI layout for each service from the folders below -images, and the files from -files. It prints the
SHA-256 of the release's manifest, which is the release's identity.
`

func main() {
	if err := run(os.Args[1:], os.Stdout); errors.Is(err, errUsage) {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	} else if err != nil {
		fmt.Fprintln(os.Stderr, "prifly-release:", err)
		os.Exit(1)
	}
}

var errUsage = errors.New("usage")

type tools map[string]string

func (t tools) String() string { return "" }
func (t tools) Set(s string) error {
	name, version, ok := strings.Cut(s, "=")
	if !ok || name == "" || version == "" || t[name] != "" {
		return errUsage
	}
	t[name] = version
	return nil
}

func run(args []string, out io.Writer) error {
	if len(args) == 0 {
		return errUsage
	}
	f := flag.NewFlagSet(args[0], flag.ContinueOnError)
	f.SetOutput(io.Discard)
	built := tools{}
	commit, images, files := f.String("commit", "", ""), f.String("images", "", ""), f.String("files", "", "")
	f.Var(built, "tool", "")
	if f.Parse(args[1:]) != nil || f.NArg() != 1 || args[0] == "make" && (*commit == "" || *images == "" || *files == "" || len(built) == 0) {
		return errUsage
	}
	dir := f.Arg(0)
	switch args[0] {
	case "make":
		lineage, err := store.Lineage()
		if err != nil {
			return err
		}
		in := func(dir string, names []string) map[string]string {
			m := map[string]string{}
			for _, n := range names {
				m[n] = filepath.Join(dir, n)
			}
			return m
		}
		made, err := release.Make(dir, release.Manifest{Commit: *commit, Database: lineage[len(lineage)-1].ID, Tools: built},
			in(*images, release.Services), in(*files, release.Files))
		if err != nil {
			return err
		}
		fmt.Fprintln(out, made)
		return nil
	}
	return errUsage
}
