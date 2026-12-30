package admission_test

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/admission"
	"github.com/blac9216/PriFly/internal/api"
)

// TestThePriflyCommandImports runs the built command against the door, the import and a database.
func TestThePriflyCommandImports(t *testing.T) {
	prifly, socket := filepath.Join(t.TempDir(), "prifly"), filepath.Join(t.TempDir(), "s")
	if out, err := exec.Command("go", "build", "-o", prifly, "../../cmd/prifly").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	importer, down, dir, large, states := admission.Begin(t)
	hasty := socket + "-hasty" // a door that doesn't wait long for the outcome
	for path, wait := range map[string]time.Duration{socket: time.Minute, hasty: time.Second} {
		l, err := net.Listen("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		go (&api.Server{Actors: map[uint32]string{uint32(os.Getuid()): "act_" + strings.Repeat("0", 32)}, Import: importer.Import, Folder: t.TempDir(), Wait: wait}).Serve(l)
	}
	run := func(args ...string) (string, int) {
		c := exec.Command(prifly, append([]string{"bundle", "import"}, args...)...)
		out, _ := c.CombinedOutput()
		return string(out), c.ProcessState.ExitCode()
	}
	if out, code := run(socket+"x", dir); code != 3 || !strings.Contains(out, "no such file") {
		t.Errorf("without a door: exit %d: %s", code, out)
	}
	// The answer is lost while storage is down, and the command that the message shows gets it.
	down.Store(true)
	lost, code := run(hasty, dir)
	again := regexp.MustCompile(`To ask again: prifly bundle import --command "(cmd_[0-9a-f]{32})" `).FindStringSubmatch(lost)
	if code != 3 || again == nil {
		t.Fatalf("exit %d: %s", code, lost)
	}
	down.Store(false)
	if err := importer.Lane.Retry(t.Context()); err != nil {
		t.Fatal(err)
	}
	first := ""
	for range 2 {
		out, code := run("--command", again[1], socket, dir)
		if code != 0 || !regexp.MustCompile(`result: saved command="`+again[1]+`" package="pkg_[0-9a-f]{32}" sequence=\d+ generation=7 producer="planner"\n$`).MatchString(out) ||
			!strings.Contains(out, "checked, not saved: ") || first != "" && out != first {
			t.Fatalf("exit %d: %s, and before: %s", code, out, first)
		}
		first = out
	}
	if out, code := run("--command", again[1], socket, large); code != 1 || !strings.Contains(out, "used for another bundle") {
		t.Errorf("the command of another plan: exit %d: %s", code, out)
	}
	if out, code := run(socket, large); code != 0 {
		t.Errorf("nearly 8 MiB: exit %d: %s", code, out)
	}
	if got := states(); !slices.Equal(got, []any{"PROPOSED", "PROPOSED"}) {
		t.Errorf("an import starts something: %v", got)
	}
	if err := os.WriteFile(filepath.Join(dir, "wi1"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, code := run(socket, dir); code != 1 || !strings.Contains(out, `finding: "digest-mismatch `) || !strings.Contains(out, "result: refused ") {
		t.Errorf("a changed file: exit %d: %s", code, out)
	}
}
