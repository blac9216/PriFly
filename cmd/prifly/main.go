// Command prifly is the PriFly owner/operator CLI. This initial cut supports
// "version", "bundle inspect", "bundle import", the lists of what is published and "release"; any other input, including no arguments, fails clearly
// with a non-zero exit and usage text rather than a silent no-op.
package main

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/blac9216/PriFly/internal/buildinfo"
	"github.com/blac9216/PriFly/internal/bundle"
)

const usage = `Usage: prifly <command>

Commands:
  version                               Print the subject identity (version, commit, schema) for this build.
  bundle inspect [--json] <bundle-dir>  Validate a local external planning bundle; stages or starts nothing.
                                        --json prints one BundleInspection/v2 object instead of text.
  bundle import [--command <id>] <socket> <bundle-dir>
                                        Save a reviewed plan through priflyd's socket; starts nothing.
                                        --command asks again for the outcome of an earlier import.
  <family> list [--json] [--state <state>] [--after <place>] <socket>
                                        List what is published, the newest first, 50 at a time.
                                        A family is work, attempt, attention or validation.
  <family> show [--json] <socket> <id>  Show one of them, and what has to do with it.
  status <socket>                       Tell the owner whether PriFly is active, why not, and what helps.
  release [--replace <release>] <socket> <package> <phase> <attempts> <worker-minutes>
                                        Show the owner exactly what they would release, and release it
                                        once they have typed the words it asks for.
  release confirm <socket> <action>     Do the same for what an open question asks.
  release list <socket> <initiative>    List an Initiative's releases, the last confirmed first.
  attention not-clear <socket> <item> <revision> <what>
                                        Say what isn't clear in a question. That is no answer: it stays open.
  attention reword <socket> <item> <revision>
                                        Put the parts on standard input, as JSON, in place of the same ones.
  attention allow <socket> <item> <revision>
                                        Have PriFly try a held upload again.
  attention cancel <socket> <command>   End a command that waits for a file to be stored. It is refused for good.
  attention observe <socket>            Record the observation on standard input, as JSON.
  attention end <socket> <item> <revision> <why>
                                        End an observation.
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run implements the CLI's dispatch against injected argv/streams and
// returns the process exit code, so it is unit testable without a
// subprocess.
func run(args []string, stdout, stderr io.Writer) int {
	if len(args) >= 1 && args[0] == "version" {
		if len(args) > 1 {
			fmt.Fprintf(stderr, "prifly: version takes no arguments (got %s)\n\n", quoteArgs(args[1:]))
			fmt.Fprint(stderr, usage)
			return 2
		}
		fmt.Fprintln(stdout, buildinfo.Current().String())
		return 0
	}

	if len(args) >= 2 && args[0] == "attention" && args[1] != "list" && args[1] != "show" {
		return runQuestion(args[1:], os.Stdin, stdout, stderr)
	}
	if len(args) >= 1 && args[0] == "status" {
		return runStatus(args[1:], stdout, stderr)
	}
	if len(args) >= 1 && families[args[0]] != "" {
		return runQuery(args, stdout, stderr)
	}
	if len(args) >= 2 && args[0] == "bundle" && args[1] == "import" {
		return runImport(args[2:], stdout, stderr)
	}
	if len(args) >= 1 && args[0] == "release" {
		return runRelease(args[1:], os.Stdin, stdout, stderr)
	}
	if len(args) >= 1 && args[0] == "bundle" {
		return runBundle(args[1:], stdout, stderr)
	}

	cmd := "<none>"
	if len(args) > 0 {
		cmd = args[0]
	}
	fmt.Fprintf(stderr, "prifly: unknown command %s\n\n", bundle.Quote(cmd))
	fmt.Fprint(stderr, usage)
	return 2
}

// quoteArgs renders args the way fmt's %q renders a []string — the elements
// quoted, space separated, in brackets — but through bundle.Quote, which is
// strconv.QuoteToASCII. %q is strconv.Quote, which escapes what is not
// printable and leaves printable non-ASCII alone, so an argument carrying a
// homoglyph or a combining mark reaches the operator's terminal as itself.
// Argv is operator-supplied, and a script iterating a hostile bundle
// directory's entries supplies names that directory chose.
//
// bundle.Quote takes any and has no []string case — it would return the string
// "object" for a slice — so the elements are rendered one at a time.
func quoteArgs(args []string) string {
	quoted := make([]string, len(args))
	for i, arg := range args {
		quoted[i] = bundle.Quote(arg)
	}
	return "[" + strings.Join(quoted, " ") + "]"
}
