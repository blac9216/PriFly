//go:build linux

package assign

import (
	"errors"
	"fmt"
	"io/fs"

	"github.com/blac9216/PriFly/internal/candidate"
	"github.com/blac9216/PriFly/internal/correction"
	"github.com/blac9216/PriFly/schemas/worker"
)

// tool is one that a Worker really has, with its name in each harness.
type tool struct {
	name, category, claude, codex, need, purpose, effects, invocation, output, errors string
	writes                                                                            bool
}

// part is how many bytes a Worker reads at a time. Codex CLI 0.177.4 drops the middle of an answer of more than about 40,000
// characters, and Claude Code 2.1.346 only a short preview of a command's output of more than 30,000.
const part = 20_000

var cut = fmt.Sprintf(" An answer of more than %[1]d bytes may lose a part without a word, however few lines it has. So send output that could be longer to a file under /tmp. "+
	"See a file's size first, with wc -c FILE in the shell, and read a longer one in parts: head -c %[1]d FILE, then tail -c +%[2]d FILE | head -c %[1]d, and so on to its end.", part, part+1)

var tools = []tool{
	{name: "given", category: "ContextRead", claude: "Read", codex: "exec_command", need: "required", purpose: "Reads the files that references name with a path.", effects: "None.",
		invocation: "Give it the path. With exec_command: cat PATH, or its parts.", output: "The file's text. It is laid out for reading, so a digest that you take of the file is another than the one of its reference." + cut, errors: "A file that is missing is a contract error: send that report."},
	{name: "send", category: "ContextRead", claude: "Bash", codex: "exec_command", need: "required", purpose: "Sends a message to PriFly.", effects: "Saves a result and a blocker. The other kinds are kept only while the attempt runs, and a restart of PriFly forgets them.",
		invocation: "Write the body to a file, and run prifly-worker send KIND BODY.json, where KIND is result, context_request, blocker or contract_error. For a result, -status completed or -status incomplete goes before send.",
		output:     "One line of JSON, the receipt. Exit code 0 is released, and 3 is rejected with the reason.",
		errors:     "After exit code 1, 4 or 5 run the very same command again: it sends the same message, and nothing twice. After 64 or 65 nothing was sent: put right what the error names. After 3 the reason decides. Correct what was malformed or too_large, and send no more of a kind that is too_many. not_running: nothing now. After refused, not_allowed, expired, already_ended or command_conflict, stop."},
	{name: "status", category: "ContextRead", claude: "Bash", codex: "exec_command", need: "optional", purpose: "Asks what became of a message.", effects: "None.",
		invocation: "prifly-worker status COMMAND_ID, with the command_id of the receipt. A message that isn't saved has none there.", output: "The same receipt as send.", errors: "As for send."},
	{name: "shell", category: "ProjectRead", claude: "Bash", codex: "exec_command", need: "required", purpose: "Reads the repository and its history, with git, grep and sed.", effects: "None, if you only read.",
		invocation: "Run it in /work/tree.", output: "What the program prints." + cut, errors: "An exit code other than 0. Read what was printed."},
	{name: "code", category: "ProjectRead", claude: "mcp__code__find_symbol, and the others that begin with mcp__code__", codex: "mcp__code__find_symbol, and the others that begin with mcp__code__", need: "optional",
		purpose: "Looks up Go code: symbols, their uses and what the compiler says.", effects: "None for the tools that only look up.", invocation: "Each tool shows its own arguments.",
		output: "The answer, and the commit and tools that it rests on. A long one may lose a part without a word, so ask for little at a time.", errors: "An answer that could be out of date is an error. Read the code itself then."},
	{name: "edit", category: "RepositoryWrite", claude: "Edit, Write", codex: "apply_patch", need: "required", purpose: "Changes files.", effects: "Changes the workspace.",
		invocation: "Only on files in /work/tree and under /tmp. Commit with git.", output: "What was changed.", errors: "Nothing is changed if it fails. Read the file again first.", writes: true},
	{name: "check", category: "CheckRun", claude: "Bash", codex: "exec_command", need: "required", purpose: "Builds, and runs tests and other checks.", effects: "Writes caches in /work/cache and files under /tmp.",
		invocation: "Run it in /work/tree, and note the command, when it started and ended, and its exit code.", output: "What the program prints." + cut, errors: "A check that can't run is one that didn't run. Never call it passed."},
}

func (f *filling) tools(harness, job string) {
	for _, t := range tools {
		if t.writes && job == correction.Review {
			continue
		} else if t.name == "send" && job == correction.Again { // no other job has io.progress
			t.effects += " Progress is saved if it is a size statement."
			t.invocation += " KIND may also be progress, with -number N before send, higher each time."
			t.errors += " After old_progress, give a higher number."
		}
		exposed := t.claude
		if harness == "codex-cli" {
			exposed = t.codex
		}
		at := "tools." + t.name + "."
		for field, text := range map[string]string{"category": t.category, "exposed_name": exposed, "need": t.need, "purpose": t.purpose, "effects": t.effects, "invocation": t.invocation, "errors": t.errors} {
			f.text(at+field, "%s", text)
		}
		f.refer(at+"input", about("tool_contract", t.name+".input", "the harness, which shows the tool's own schema", "governing", 1, "", []byte(t.invocation)))
		f.refer(at+"output", about("tool_contract", t.name+".output", "Factory", "governing", 1, "", []byte(t.output)))
	}
}

// shown names the examples of each job's result. The second one shows only what is added to the contents of the first.
var shown = map[string][]string{correction.Again: {"implementer"}, correction.Correct: {"implementer", "correction"}, correction.Rebase: {"implementer", "rebaser"}, correction.Review: {"reviewer"}}

// reports fills in how the Worker reports. packets.Build adds the schemas.
func (f *filling) reports(job string) {
	receipts := map[string]string{"result": "released: it is saved, and this attempt is over. That says nothing of whether it is right.", "context_request": "released: PriFly has it. No answer comes in this attempt.",
		"blocker": "released: it is saved. End with a result all the same.", "contract_error": "released: PriFly has it. Do nothing in the repository then."}
	if job == correction.Again {
		receipts["progress"] = "released: your size statement is saved, and you may change files. Anything else says that it isn't."
	}
	for name, receipt := range receipts {
		files := []string{name}
		if name == "result" {
			files = shown[job]
		} else if name == "progress" {
			files = []string{"size_statement"}
		}
		for _, file := range files {
			raw, err := worker.Files.ReadFile("examples/" + file + ".1.json")
			if errors.Is(err, fs.ErrNotExist) { // the form of its result comes with the job
				err = fmt.Errorf("nobody has made an example of %s yet: %w", file, candidate.ErrNotYet)
			}
			if err != nil {
				f.err = errors.Join(f.err, err)
				return
			}
			f.refer("io."+name+".example", about("example", file, "made up: it shows the form, and no answer to this job", "evidence", 1, "", raw))
		}
		f.text("io."+name+".destination", "send")
		f.text("io."+name+".receipt", "%s", receipt)
	}
	f.text("io.submission_status.destination", "status")
	f.text("io.submission_status.receipt", "The same as the message's own.")
	schema, err := worker.Files.ReadFile("message.1.json")
	if err != nil {
		f.err = errors.Join(f.err, err)
		return
	}
	f.refer("io.submission_status.schema", about("schema", "worker_message", "Factory: prifly-worker makes this message from the body that you give it", "governing", 1, "", schema))
	f.refer("io.submission_status.example", about("example", "receipt", "made up", "evidence", 1, "", fmt.Appendf(nil, `{"outcome":"released","command_id":"cmd_%032d"}`, 1)))
}
