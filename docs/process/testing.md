# Testing

## Required checks

- `design-docs` and `go` — both required status checks on `workflow-main`
  (`gh api repos/blac9216/PriFly/rulesets/23306001`, read live 2026-09-17; the owner
  authorized adding `go` on [#143](https://github.com/blac9216/PriFly/issues/143),
  applied by the orchestrator
  ([issue comment](https://github.com/blac9216/PriFly/issues/143#issuecomment-5715010070))).

`design-docs` is the always-reporting job in `.github/workflows/docs-checks.yml`. That
workflow has no pull-request path filter, so the check is safe to require on every pull
request, including a documentation-only one. `go` is the last job in
`.github/workflows/go-checks.yml`, required the same way. It runs no suite of its own: it
waits for that workflow's other six jobs, `go-suite`, `q13-probe`, `q13-accept`, `publication`, `docker` and `priflyd`, which run at the same
time and are described below, and passes only if each of them succeeded. It always runs
(`if: ${{ always() }}`), because GitHub reports a skipped job as a success and would skip
`go` when a job it waits for fails. A failed, cancelled or skipped job therefore makes `go` red.

A newer push to a pull request ends the run of `go-checks` that it replaced, and `go` is red on the old
head. If somebody starts an old run again, that ends the newest one, which then has to be started again.
After a push to `main`, `.github/workflows/main-checks.yml` runs `scripts/ci/main-tested.sh`. If main's files are byte for
byte those of the merged pull request's head, and `go` passed on exactly that head, `go-checks` doesn't run again.
In every other case all of it runs, also after a changed `go.sum`, because other branches read the module cache of `main`'s runs.

## Commands

The executable verification surface is the canonical documentation suite below, run from
the repository root, plus the Go suite that follows it:

| Suite | Command | Environment |
|---|---|---|
| File-mode enforcement probe | `bash scripts/ci/check-mode-enforcement.sh` | Repository checkout; Bash, standard Unix tools. Exits non-zero unless this process is subject to file permission bits; see [Unprivileged-run precondition](#unprivileged-run-precondition) below. |
| Rationale pointers | `bash scripts/docs/check-pointers.sh --root .` | Repository checkout; Bash, standard Unix tools. |
| ADR index | `bash scripts/docs/adr-index.sh --root . --check` | Repository checkout. |
| Mechanical audit | `bash scripts/docs/audit.sh --root . --out <scratch-path>/gap.md` | Repository checkout; writes an ephemeral gap report outside the repository tree — never commit it. |
| Markdown links/fragments | `bash scripts/docs/check-links.sh --root .` | Repository checkout; Python 3. |
| Link-checker regression tests | `bash scripts/docs/test-check-links.sh` | Repository checkout; Python 3. |
| Go archive digest agreement | `bash scripts/docs/check-go-digest.sh --root .` | Repository checkout; Bash, standard Unix tools. Fails unless the Go toolchain row of the dependency inventory restates exactly `GO_ARCHIVE_SHA256` from `go-checks.yml`; a missing, repeated or malformed value in either file fails. |
| Go digest checker regression tests | `bash scripts/docs/test-check-go-digest.sh` | Repository checkout; Bash, standard Unix tools; mutates only scratch copies of the two files. |
| Register pin agreement | `bash scripts/docs/check-register-pins.sh --root .` | Repository checkout; Bash, Python 3. Fails unless each register row that restates a pin restates exactly what the pin holds: the age CLI and Litestream archives' versions and SHA-256s (`scripts/live/age-install.sh`, `scripts/live/litestream-install.sh`) and the Litestream version and executable SHA-256 the Q13 probe checks (`litestreamVersion`, `litestreamSHA256`); HerdR's version, protocol and SHA-256 and the attempt base image's name and index digest (the launcher's `env.sh`); every Codex CLI and Claude Code package version the two rows name (the one exact version in each `npm/*/package.json`); each Action row's commit (every `uses:` line in `.github/workflows/`, each of which must name `owner/repo@<40-hex commit>` and an Action with exactly one row, and in which a quoted, explicit (`?`) or alias mapping key is refused); and each Go module row's version-and-`h1:` pairs (the exact `go.sum` line, and the version `go.mod` requires), with every module `go.mod` requires named by exactly one row that states its pair. A missing or repeated row or pin, or a malformed value on either side, fails. So does any other line of a shell pin file that names a pin as a bare word (searched after deleting quotes and backslashes, as bash does before a builtin sees a name; a line holding `$'` or `$"` is refused outright; a trailing comment is set aside only on a plain `NAME=value` line), and any declaration or assignment of a Go pin's name elsewhere in the probe package's non-test files (the name, alone or first in a list of names, followed by an assignment, a type or `(`). Of each row it reads only the first two cells, the component and its exact identity. Not read: the Go toolchain row (`check-go-digest.sh` above), the module rows that state no `h1:` (named in its output), the CI and host tool table's other rows, the source entries, the candidate table, the product's own pin of the Litestream executable (`internal/replica` compares it with the register in a test), and values a row restates that no file in the tree pins, such as an executable's build commit or printed version, a version another module requires, or the tag beside an Action's commit. |
| Register pin checker regression tests | `bash scripts/docs/test-check-register-pins.sh` | Repository checkout; Bash, Python 3; mutates only scratch copies of the files the checker reads. |
| Readiness-checker regression tests | `bash scripts/process/test-check-readiness.sh` | Repository checkout; Bash, Python 3. |
| Pull request body | `bash scripts/process/check-pr-body.sh "$GITHUB_EVENT_PATH"` | Repository checkout; Bash, Python 3; the event file of a GitHub run. Passes with nothing checked if the event has no pull request. |
| Early-probe preflight self-test | `bash scripts/qualification/early/test-preflight.sh` | Repository checkout; Bash, Python 3; no network. Cases plus a mutant pass over scratch copies of `preflight.sh` and its schema under `${TMPDIR:-/tmp}`. |
| Live-run preflight self-test | `bash scripts/qualification/preflight/test-preflight.sh` | Repository checkout; Bash, Python 3; no network. Made-up manifests and files under `${TMPDIR:-/tmp}`. |
| Workflow/documentation agreement | `bash scripts/docs/check-ci-agreement.sh --root .` | Repository checkout; Bash, Python 3. Fails unless every step of `docs-checks.yml` and of `go-checks.yml`'s `go-suite`, `q13-accept`, `q13-probe`, `publication`, `docker` and `priflyd` jobs pairs, in order, with its Commands-table row here or appears on the checker's own written exemption list, unless no paired step carries an `if:`, `continue-on-error:` or `env:` key of its own, unless the job and workflow mappings above those steps carry only keys the checker accounts for and the `env:` block of each of those five is the one it declares, unless neither workflow holds a job the checker does not pair or declare, unless the `go` job is the one it declares, line for line (its `if:`, the jobs in its `needs:`, and its one step's `env:` and command), and no other job carries `needs:`, unless no exempt step carries an `if:` or `continue-on-error:`, unless every exempt step's `uses:`, `with:` and `run:` are the ones the checker declares for that step and its `env:` block sets only the variable names that step is declared to set, unless every exempt step sits at the position in its job's step list the checker declares for it, unless each group that `test-probe.sh` holds is named in the `ONLY` of exactly one job, and unless `doc-manifest.md`'s `## CI` list and its spelled-out count match this job's steps. |
| Agreement checker regression tests | `bash scripts/docs/test-check-ci-agreement.sh` | Repository checkout; Bash, Python 3; mutates only scratch copies of the five files it reads and of the checker itself. |
| Sanitize scan | `gitleaks detect --source . --no-banner` | Repository checkout; `gitleaks` binary on `PATH`. Run before every push — this repository is **public**. |
| Integration | No command exists until a runnable integration surface lands. | Not configured. |

These are exactly the fifteen `docs-checks.yml` steps after checkout, in that order, plus
the sanitize scan and the integration placeholder, which have no step and are the two
exempt rows the agreement checker lists by name; a manifest's **Command** field lists
these (and the Go suite below, if Go changed) in the order the log actually ran them.

Go suite (`cmd/`, `internal/`): exactly the first steps of the `go-suite` job in
`.github/workflows/go-checks.yml`, same order and flags, followed in that job by the
qualification local proofs in the table after this one. The other proofs run in the jobs `q13-accept`,
`q13-probe`, `publication`, `docker` and `priflyd`.

Toolchain: CI and the local recipe install the same go.dev archive and check it against
the same digest. Both values are pinned once, as `GO_ARCHIVE` and `GO_ARCHIVE_SHA256` on
the `go-suite` job's install step in `go-checks.yml`. The other four
jobs install from the same two values through `scripts/live/go-toolchain.sh`. Each install fails unless the runner is
Linux x86-64 and `sha256sum -c` accepts the download. `go-suite`'s step also fails unless the
archive name matches `go.mod`'s `go` directive; the script does not compare them, so a mismatch
turns `go` red through `go-suite`. Only then does it extract the archive and put its `go/bin` first
on `PATH`. CI does not use `actions/setup-go`. Locally, on Linux x86-64, from the
repository root:

```sh
GO_ARCHIVE=$(sed -n 's/^ *GO_ARCHIVE: //p' .github/workflows/go-checks.yml) &&
GO_ARCHIVE_SHA256=$(sed -n 's/^ *GO_ARCHIVE_SHA256: //p' .github/workflows/go-checks.yml) &&
curl -fsSL --proto '=https' --proto-redir '=https' -o "<scratch-path>/$GO_ARCHIVE" "https://go.dev/dl/$GO_ARCHIVE" &&
(cd <scratch-path> && echo "$GO_ARCHIVE_SHA256  $GO_ARCHIVE" | sha256sum -c -) &&
tar -C <scratch-path> -xzf "<scratch-path>/$GO_ARCHIVE"
```

The commands are one `&&` chain, so the block fails closed whether it is pasted or run as a
script: a digest that is not the pinned one makes `sha256sum -c` exit 1, the chain stops
before `tar`, nothing is extracted and the block exits 1. Otherwise
put `<scratch-path>/go/bin` first on `PATH` and export `GOTOOLCHAIN=local` and
`GOFLAGS=-mod=readonly`. The recipe checks the pinned digest, not a live read of the
go.dev index. No digest is pinned for any other OS or architecture. The Go toolchain row
of the dependency inventory in [source-register.md](../reference/source-register.md)
restates both values as the identity it dispositions; the workflow is the source of truth,
and `check-go-digest.sh` above fails the documentation suite if the row's digest differs.
To bump Go, change `go.mod`, `GO_ARCHIVE`, `GO_ARCHIVE_SHA256` and that inventory row in
one change, taking the new digest from `https://go.dev/dl/?mode=json&include=all`.

| Suite | Command | Environment |
|---|---|---|
| File-mode enforcement probe | `bash scripts/ci/check-mode-enforcement.sh` | Checkout; Bash, standard Unix tools. Runs before the toolchain install, so a container or root runner fails here naming the precondition rather than on the install. See [Unprivileged-run precondition](#unprivileged-run-precondition). |
| Identity | `git rev-parse HEAD`, then `command -v go`, `go version`, `go env GOROOT` | Checkout; pinned `go` first on `PATH`; `git` and an OpenSSH client (`ssh`) on `PATH`, which the `internal/bootstrap` tests run and fail without. Their versions are UNKNOWN pins owned by Q01 (#109). |
| Modules | `go mod verify` | Same; checks downloaded modules, including CI's restored module cache, against `go.sum`. |
| Format | `test -z "$(gofmt -l .)"` | Same; exits 1 if any file is unformatted. |
| Vet | `go vet ./...` | Same. |
| Gitleaks install | `bash scripts/live/gitleaks-install.sh --path-file "$GITHUB_PATH" --into "$RUNNER_TEMP/gitleaks"` | CI only; locally any `gitleaks` 8.30.1 on `PATH` will do. Fetches the release archive pinned in the script, checks its SHA-256 before extracting it, and extracts only `gitleaks`. |
| Unit tests | `go test -count=1 -timeout 15m -race -gcflags=modernc.org/...=-d=checkptr=0 -gcflags=modernc.org/sqlite/lib=-race=false -v ./...` | Same; uncached; `-race` needs cgo. Go ends a package after 15 minutes, for a test that hangs. It also turns on Go's pointer checks. The first `-gcflags` turns those off for the SQLite library's modules, and the second one turns the race detector off for `modernc.org/sqlite/lib` alone, which is SQLite's own code translated to Go. Both took a large part of the slowest tests' time. A misuse of pointers inside that library, or a race inside SQLite's code or over bytes while it reads them, then stops no test; but its version is pinned, its own project tests it, and PriFly has no `unsafe` code of its own. Don't leave out a package that holds copies of generic code, such as `modernc.org/sqlite` or `modernc.org/libc`: the linker may use its unwatched copy of `sync.Map` everywhere, and then reports races that don't exist and misses others. A pull request that changes the library's pinned version runs this command once without both `-gcflags`. `internal/gittransport` (#650) needs `git` and `gitleaks` on `PATH`: without `gitleaks` its tests skip, but where `CI` is set they fail. The Q13 probe's fixture tests (`scripts/qualification/early/probe/fixture_test.go`) are built only without `-race`, because each generates the 50 MiB P13 fixture, which takes minutes under the race detector; the Q13 probe proof below runs them. |
| Build | `go build ./...` | Same; keeps no binaries (add `-o <dir>/` to keep them). |
| Migration immutability | `bash scripts/ci/check-migrations-immutable.sh` | Checkout with an `origin` remote serving `main`; Bash, `git`, and the network for main's tip and, in a shallow checkout, the history of the commits (`--base REF` compares against a local ref instead). Fails if a migration under `internal/store/migrations/` in main's tip is edited, removed or renamed in `HEAD` ([ADR-0020](../adr/0020-use-timestamped-forward-only-migrations.md) §5, §12), or if the two have no common commit. A migration that landed after `HEAD` left main is named and doesn't fail: main's ruleset merges no branch that is behind. It reads the commit, not the working tree, so commit before running it. A new migration, including one whose ID is below main's latest, is not its concern. |
| Migration immutability checker regression tests | `bash scripts/ci/test-check-migrations-immutable.sh` | Bash, `git`; no network. Builds scratch repositories under `${TMPDIR:-/tmp}`. Prints one `ok` line per case and `passed: N, failed: 0`. |
| Main comparison regression tests | `bash scripts/ci/test-main-tested.sh` | Bash, `git`, `jq`, Python 3; no network. Runs `main-tested.sh` in a scratch repository against a stand-in for `gh`, and works out which runs of `go-checks` end each other from the workflow's own text. |

Qualification local proofs, the last steps of the same `go-suite` job, in this order, and
the proofs of the four jobs after it, each with a table of its own. They use
fakes, local stand-ins and crafted traces only: no signed-in harness, provider or credential,
and none is a live PASS. Four use an engine: the Q12 launcher proof, the runner's Docker and a
Worker Docker it starts, and the HerdR, attempt folders and container client proofs, the runner's Docker. Seven of these steps use the network: the Age install, the stored-files check, both steps of the Q13 probe proof and
the HerdR and container client proofs, each to fetch a release asset pinned by SHA-256 (the HerdR and container client proofs also two base images pinned by digest and a Go module checked against `go.sum`), and the Q12 launcher proof, for HerdR's
release asset pinned by SHA-256, npm packages pinned by their lockfiles' integrity, and the
attempt image's base pinned by digest.

| Suite | Command | Environment |
|---|---|---|
| Runner namespace setting | `sudo sysctl -w kernel.apparmor_restrict_unprivileged_userns=0` | CI only, on the disposable GitHub-hosted runner, whose AppArmor setting otherwise makes `unshare -r` fail (`write failed /proc/self/uid_map: Operation not permitted`). Do not run it on a shared or development host; there, the probe below shows whether the host already allows namespaces. |
| Namespace probe | `unshare -rm mount -t tmpfs none /tmp` | Linux with unprivileged user and mount namespaces; the mount exists only inside the namespace. Exits non-zero where the host denies them (for example an AppArmor user-namespace restriction), and the job fails rather than skipping the harness proof. |
| Evaluator vet | `go vet scripts/qualification/early/result.go` | Pinned `go` first on `PATH`; `result.go` is `//go:build ignore`, so `go vet ./...` skips it. |
| Evaluator proof | `bash tests/qualification/early_harness/test-result.sh` | Same; `jq`. Builds `result.go` under `${TMPDIR:-/tmp}`; prints one `ok` line per case and `failures: 0`. |
| Harness proof | `bash tests/qualification/early_harness/test-harness.sh` | Same; `python3` (its `pty` module drives the Ctrl-C cases, so pseudo-terminals must be available), `setsid`, `ps`, `timeout` from GNU coreutils or uutils coreutils (the runner kills an expired or interrupted call's process group itself, so the proof passes with either first on `PATH`), the `en_US.UTF-8` locale, and the namespaces above; `TMPDIR` with no upper case (#240). Start it from a foreground shell: a background job of a non-interactive shell inherits SIGINT ignored, which bash cannot trap, and the first check then fails naming that cause. Prints one `ok` line per check and `failures: 0`. |
| Age install | `bash scripts/live/age-install.sh --path-file "$GITHUB_PATH" --into "$RUNNER_TEMP/age"` | CI only, for the proof below; locally any `age` and `age-keygen` on `PATH` will do. Fetches the age v1.3.2 release archive pinned in the script, checks its SHA-256 before extracting it, and extracts only `age` and `age-keygen`. The proof below runs it through a `curl` shim. |
| Live-probe scripts proof | `bash scripts/live/test-live.sh` | Pinned `go` first on `PATH`; `jq`, `age`, `age-keygen`, `ssh`, `ssh-keygen`, `python3`, `setsid`, `timeout`, and the namespaces above. Checks `scripts/live/` (#387, #395, #401, #410, #429, #431, #433, #437, #439, #441, #444, #448, #457, #527, #542, Q31) on local files: how `rehearse-q13.sh` judges a finished rehearsal (the rehearsal itself runs in `rehearse-q13.yml`), the budget check, the budget runs list through a `gh` shim, both ledgers, the harness-time bound, the reaper's selection, the encrypted bundle, which each of its two recipients' keys opens alone and a third does not, and that both `live-probe.yml` jobs encrypt to both recipients (#431) and upload the encrypted file and nothing else (#444), that only the `run` and `teardown` jobs name an environment, with the rehearsal reading no secret or setting and making its own canary (#542), the step `run-live.sh`'s last job-log line names on a non-zero exit (#431), the manifest builder, the SSH host-key pin, the R2 key sets `r2-mint.sh` signs against what Cloudflare's published example gives for the same inputs (#429), the Codex sign-in's expiry, through `run-live.sh` with made-up tokens on a fixed clock (#433), `run-live.sh` whole on shims for `aws`, `ssh`, `curl` and `git`, for the order of every R2 request, host call and ledger charge in a q13 run, a q12 run and each setup, ledger-write and runner failure (#437, #439), with the exits that settle `q13`'s envelope (#448) and the read-back of the settled ledger (#527), and the ledger #458 starts from: refused while it holds the whole envelope, and with the owner's inventory admitted up to the real `publication.sh`'s first ticket (#457), and the Q13 probe's host wiring (the Litestream install through a `curl` shim, the probe's environment, `host-run.sh`'s q13 calls, with the systemd scope they run in, the records of its limits and what those are held to, on a stand-in record, and the logs (#441) and the probe's outputs (#527) copied after the runner) and `host-run.sh`'s q12 calls (#439), and its `apt-get` calls through a shim that fails as a held lock does, with the wait between tries and the refusal after 30 (#444), the new `update` before each repeated `install` and the deadline both share (#448); the age install through a `curl` shim (a stand-in archive refused with nothing extracted, a copy pinning the stand-in's digest extracting only `age` and `age-keygen`, the release URL, and the pin against the source register's S76) (#410); the three probe-host deletion lines as `live-probe.yml`'s teardown job, `probe-reaper.yml` and `run-live.sh`'s launch write them, with the deletion steps' `env:` entries as written, and that exactly one line of the `run` job names `run-live` (a `run:` block's lines included) and it is in step 4, and that step's `AWS_REGION` and `PROBE_SECURITY_GROUP` entries against the teardown step's; a step key, `env:` key or entry that the reader cannot read, or a second `env:` key in a step, prints an unread line, and no such line may appear in the `run` job (#410), and `teardown.sh` through an `aws` shim; then the rehearsal's ledger after each exit of a stub `publication.sh` (#448), and one whole rehearsal with the fake launcher and fake probe, in which a call to `aws`, `curl` or `ssh` fails the proof (#457). No AWS, Cloudflare, R2, GitHub API, harness or credential. On a host whose PID 1 does not reap orphaned processes (some containers), run it under a subreaper, or the fake launcher's writers stay as zombies and the rehearsal's harness verdict is a rejection. Prints one `ok` line per case and `failures: 0`. |

The `q13-probe` job, exactly these steps in this order. This job and the three after it run at the same time as `go-suite`.
The Q13 probe proof is divided between this job and `q13-accept`, because its group `accept` alone takes about as long as
all of its other groups and as each of the other jobs. Without `ONLY` the proof runs every group. The agreement checker
fails unless the two jobs together name each group of the script once.

| Suite | Command | Environment |
|---|---|---|
| File-mode enforcement probe | `bash scripts/ci/check-mode-enforcement.sh` | As in the Go suite: before the toolchain install. |
| Modules | `go mod verify` | Checkout; pinned `go` first on `PATH`. |
| Stored-files check proof | `bash scripts/live/test-check-stored.sh` | Pinned `go` first on `PATH`; `curl`, `python3`, `base64`, `sha256sum`; the pinned Litestream, as for the Q13 probe proof (`LITESTREAM`, or its one download). Runs `scripts/live/check-stored.sh`, the check that `check-stored.yml` makes of the files #458's paid run stored, on small databases that Litestream replicated, served by the Q13 probe proof's S3 stand-in. Cases: sound rounds, with and without a snapshot; a value that breaks a `CHECK` rule; a broken reference; another digest; a gap, an absent and a doubled folder; files that cannot be restored; brief and lasting storage failures; the request limit; a listing of two pages and one that does not say it is whole; a control that is not caught; and a key that can write, reaches further or lasts longer. After every run it compares the requests counted with those received, all of them GET, and looks for the key and the rows' values in the output. It also reads the workflow's trigger, permissions, environment and the one step that gets the parent token. It is not R2. Prints one `ok` line per case and `0 failed`. |
| Publication with Litestream | `bash tests/litestream/test-real.sh ./internal/publication` | Pinned `go` first on `PATH`; `curl`, `tar`, `sha256sum`; the network for one download, the Litestream release archive that `scripts/live/litestream-install.sh` pins (none if `PRIFLY_LITESTREAM` names the program). Runs all tests of the package with the real Litestream and a stand-in for the storage, without the race detector, in about six minutes. `go-suite` skips those that need the program. Fails if a test fails or is skipped. |
| Q13 probe proof | `ONLY="refusals group fixture image damage" bash tests/qualification/early_publication/test-probe.sh` | Pinned `go` first on `PATH`; `jq`, `curl`, `tar`, `python3`, `setsid`, `flock`, `pgrep`, `timeout`, `sha256sum`; the network for one download, the Litestream 0.5.20 release archive from GitHub, which `scripts/live/litestream-install.sh` checks against the SHA-256 pinned there before it is extracted (set `LITESTREAM` to a checked 0.5.20 executable to skip it). Builds `scripts/qualification/early/probe.sh`'s probe with `CGO_ENABLED=0` and the S3 stand-in `s3-standin.go`, then calls the probe and its gateway directly for the refusal cases, for an audit beside a lane step and for the fixture record's `FULL` receipt, which the step writes only once the lineage's first position holds the rows of a second build (#504); saves groups of up to 16 commands through the probe's group verbs, each with one sync, verification and record update; and runs the probe package's Go tests without `-race`, the fixture tests among them (P13 counts and states, the golden generator identity and size, the schema digest of #414's migration plus the one fixture-provenance table, the migration ledger row, every record against its JSON Schema, and commit). Its image group runs the verifier image's tests on files that Litestream itself writes to the stand-in (#480), about 2 minutes more: the image is byte-equal to a stock restore at each of at least 500 positions, across compactions at each level and snapshots; at the last one every row of every table equals the writer's database, read through SQLite; and each V03c and V03g fault in a file that Litestream wrote is refused, and so is the file with every page of the database that Litestream writes after a `VACUUM` (#487), and a lineage whose writer's file was damaged before Litestream first read it is refused (#504). It also reseeds the image and audits a published position with Litestream's own restore, before and after its compacted files are damaged (#454). Those tests skip in any other `go test` run. Its damage group (#456, V10a) runs `publication.sh` behind a wrapper that damages the snapshot or a compacted file just before the second audit, by one inverted byte or by one changed letter under valid checksums (`damage.go`), and expects that audit to stop the run, about 3 minutes more. `probe.sh`'s source binding is checked on a scratch tree holding the probe, `go.mod`, `go.sum` and `internal/store`: an unedited copy runs, and an edit to a probe source, a migration, a record schema, an `internal/store` source or the coordination record schema exits 3. No R2, credential or real run; a run against the stand-in is never a Q13 PASS. The slowest step of the job, about 8 minutes on GitHub before the proof was divided (#753). Prints one `ok` line per case and `0 failed`. |

The `q13-accept` job, exactly these steps in this order.

| Suite | Command | Environment |
|---|---|---|
| File-mode enforcement probe | `bash scripts/ci/check-mode-enforcement.sh` | As in the Go suite: before the toolchain install. |
| Modules | `go mod verify` | Checkout; pinned `go` first on `PATH`. |
| Q13 probe proof, group accept | `ONLY=accept bash tests/qualification/early_publication/test-probe.sh` | Same tools, download and build as the Q13 probe proof above. Runs `publication.sh` over the fixed three-run procedure with the real probe, the Litestream daemon and the stand-in, on the virtual clock, while the stand-in briefly fails every kind of request the probe repeats (#576; `FAIL_EVERY` sets another failure, by hand), expects the evaluator to accept the trace with every audit equal (#456), and compares its use with the requests the stand-in received. Also checks that every command left the database at or under 64 MiB and prints the largest size measured, and reads each run's coordination record from the stand-in: the PRD §23.4 field set, the generation and lifecycle state recorded `UNKNOWN` with their reasons, and the run's last published frontier. Reads each run daemon's `serve.log`: one `forwarded` line for each request the stand-in answered, with the status it gave and the body bytes sent, or an `upstream` line if the client went first (`accounted.sh` compares both with the trace and the stand-in's log), the P4 database settings as read back, and no key, secret or signature. No R2, credential or real run, and never a Q13 PASS. The slowest step of the job, about 10 minutes on GitHub before the proof was divided, because each command restores the 50 MiB fixture database and checks it. Prints one `ok` line per case and `0 failed`. When a case fails it also prints a bounded failure report, since the work directory it keeps dies with a CI runner: `publication.sh`'s exit and output tails, the trace's `cmd` count and last line, every entry that did not publish, each probe error with its step, and the run daemons' and Litestream's log lines from that step's wall-clock window. |

The `publication` job, exactly these steps in this order. It runs at the same time as `go-suite`, which
would otherwise take about ten minutes longer.

| Suite | Command | Environment |
|---|---|---|
| File-mode enforcement probe | `bash scripts/ci/check-mode-enforcement.sh` | As in the Go suite: before the toolchain install. |
| Modules | `go mod verify` | Checkout; pinned `go` first on `PATH`. |
| Publication input proof | `bash tests/qualification/early_publication/test-input.sh` | Pinned `go` first on `PATH`; `jq`. Builds `fixture.go` under `${TMPDIR:-/tmp}`; no namespaces, locale or network. Prints one `ok` line per case and `0 failed`. |
| Publication evaluator proof | `bash tests/qualification/early_publication/test-fixture.sh` | Same; also `sha256sum` and `timeout`. Prints one `ok` line per case and `0 failed`. |
| Publication runner proof | `bash tests/qualification/early_publication/test-publication.sh` | Same, plus `setsid`: the runner gives each probe call its own process group and bounds it itself, rather than through `timeout`. Runs `scripts/qualification/early/publication.sh` against the fake probe and placeholder manifest in `tests/qualification/early_publication/`, most groups on a virtual clock (`PATH` shims for `date` and `sleep`, with `flock` on its file), one of them over short schedules in which uploads overlap lane steps and in which the runner is killed before and after each ledger write (`pgrep`), one over short schedules, most on the real clock, in which audits of the saved copy fail, fall due and run late beside the lane (#456), and one on the real clock over a procedure scaled to 21 commands, that one with a `PATH` `timeout` adding the 100 ms poll of uutils coreutils 0.8.0, which the runner must never call; no Litestream, R2, credential, network or real run. Prints one `ok` line per case and `0 failed`. |

The `docker` job, exactly these steps in this order. They are the five proofs that use an engine.

| Suite | Command | Environment |
|---|---|---|
| File-mode enforcement probe | `bash scripts/ci/check-mode-enforcement.sh` | As in the Go suite: before the toolchain install. |
| Modules | `go mod verify` | Checkout; pinned `go` first on `PATH`. |
| Runner namespace setting | `sudo sysctl -w kernel.apparmor_restrict_unprivileged_userns=0` | As in the `go-suite` job's table above. |
| Q12 launcher proof | `bash tests/qualification/early_harness/test-launcher.sh` | Pinned `go` first on `PATH`; `docker` reaching a Docker engine at `/var/run/docker.sock` (`ENGINE` names another), `dockerd`, `unshare` and `sudo -n` or root (it starts a second dockerd as Worker Docker and mounts a loop device), a cgroup v2 host with at least 3 CPUs and 5 GiB of free memory, `curl`, `jq`, `openssl`, `python3`, `setsid`, `timeout`; the network for HerdR 0.9.5's release asset (checked against the SHA-256 in `scripts/qualification/early/launcher/env.sh`; set `HERDR` to a checked binary to skip the download), npm and Docker Hub; `TMPDIR` with no upper case (#240). Runs `launcher/host.sh up`, which builds both real attempt images from the pinned lockfiles, mounts the 8 GiB workspace file system and measures the four P9a limits (#441), then checks that a limit set too low or a reading that shows it not holding fails, checks the images' versions and their CA certificates, takes the real Codex and the real Claude Code through `launcher.sh`, a model call and the submit command to a typed result, against a stand-in provider the proof runs (`tests/qualification/early_harness/provider/`; Codex over TLS that it trusts only through its image's CA bundle), then runs `harness.sh` and each launcher verb on stand-in images (`tests/qualification/early_harness/standin/`) that submit through the real `submit.sh`, with the limits each verb reads back and records. Beyond those downloads it contacts nothing: every container that runs a real harness has no network but loopback, so the made-up credentials reach only the stand-in provider, and the names each harness looks up are logged and printed. It shows nothing about a real sign-in, a provider's real answers or its first-run screens, and is never a Q12 PASS. On a host whose PID 1 does not reap orphaned processes, run it under a subreaper. Behind a TLS-intercepting proxy, set `PRIFLY_ATTEMPT_BASE` to a base image that trusts its CA. The step took 5 min 31 s in CI with the images built from nothing, before three more measurement cases and the two real-harness runs were added. Prints one `ok` line per check and `failures: 0`. |
| HerdR client proof | `bash tests/herdr/test-real.sh` | Pinned `go` first on `PATH`; `curl`, `sha256sum`, and `sudo -n` or root; `docker` reaching an engine, with Compose and BuildKit, whose socket is `/var/run/docker.sock` (`ENGINE` names another); `prlimit`; the network for HerdR 0.9.5's release asset (checked against the SHA-256 in `scripts/qualification/early/launcher/env.sh`; set `HERDR` to a copy to skip that download), and, for the image's build, the same asset again, which `prifly-herdr` checks before it runs it, `golang.org/x/sys` from the Go module proxy, checked against `go.sum`, and two base images from Docker Hub, pinned by digest. Starts a private HerdR server in a new directory and runs the tests of `internal/herdr` that are built only with `-tags herdr` (#536): a program started with spaces, quotes, `$(...)`, `;` and a newline in its arguments gets exactly those, as the only process of its workspace's only pane; a second start leaves the focus where it was; a missing program is refused; the first reading records a compiled program, and never a script or a program that ended (#569); a started program is watched until it ends, becomes another program or loses its pane, and through a normal restart and a kill of the server, after which it is lost and the new shell has received nothing; what a pane shows is returned without control characters and up to a limit, with whether it was cut, and for a lost pane no text is returned (#539); and, as root, a server that another user runs gets no request. Also starts servers through `Launch` and `prifly-herdr` (#570): each gets an empty home, updates and resume off, and a fixed environment without the parent's credential; a changed program is refused before it runs, and a second start at once is refused; a server's death is reported and `prifly-herdr` ends; a server left behind is stopped, and an unknown one is refused and left alone, with its home; a socket that a killed server left before it was private is taken over (#622); when `prifly-herdr` is killed, also at 20 moments of its start, its server ends too and the next one is ready. Through the service for the controller (#572): a pane is started, found again among others by its exact program, looked at up to the limit and closed, so is a pane whose program was replaced, and after a restart the old one is lost and is not closed. `prifly-herdr` also ends, with its server, when it can't accept a connection. Last, the whole of `deploy/runtime/compose.yaml`, with made-up users (#604): the controller's user starts, looks at, lists and closes a pane, which runs the launcher's attach mode and shows the launcher's answer, also after Ctrl-C and Ctrl-S were typed into it while the launcher was away; three other users are refused; `herdr` has the launcher's folder read-only and no socket of the engine; the launcher's settings name the sockets that are really mounted and the operator's users; `herdr` runs as user 10001 on private folders; both services are of the commit that the test gave them, and a controller of another commit is told so and launches nothing (#812); on those services, a stand-in Worker reports through its socket what it was given, and its result is published; another one's messages are accepted, also after the controller is replaced, and refused with another attempt's file and once another generation took over (#75); attempts are launched, and each gets its result after the launcher, the pane, the container or HerdR went away (#622), in a folder below `/srv`, which needs `setcap` and GNU `tar`; and `herdr` comes back without a pane after `prifly-herdr` or the server is killed. Fails if HerdR is missing or differs, or if any of the eighteen tests did not run. |
| Attempt folders proof | `bash tests/workspaces/test-real.sh` | Pinned `go` first on `PATH`; `docker` reaching a Docker engine at `/var/run/docker.sock` (`ENGINE` names another), `git`, `setcap`, GNU `tar`, and `sudo -n` or root; a host whose `/` is a whole file system, and is on a disk that keeps file capabilities; no network. Checks `internal/workspaces` (#593, #77) on folders below a new one in `/`, which it removes: a Work Item's files pass from attempt to attempt and stay, and an earlier attempt's user can no longer read or write them; a reviewing attempt gets clean folders of its own; an earlier attempt's user and this one's can't replace a mount's source or a folder above it; a folder above that another user owns, or that others may write to, that is missing or a link is refused, and so is a source of another user's; what an attempt can do in its folders from inside a container; that root can still swap one between the check and the start, which is the limit; and that a container of a user other than root can make the check only with the host's `/` and three capabilities. Fails if a test did not pass. |
| Worker engine proof | `bash tests/workerdocker/test-real.sh` | `docker` reaching a Docker engine, with Compose; `sudo -n` or root; the network for one image from Docker Hub, pinned by digest. Starts the service in `deploy/worker-engine/compose.yaml` (#804) as a project of its own, with a new folder in `/srv`, and removes both. It checks that this engine is another one than the engine that runs PriFly, that it has only the folders for attempts of the machine, no network and the limits in the file, who may open its socket, that it comes back after it was killed, and that it runs a container in a network like those of a Worker. It prints one `ok` line for each check. |
| Container client proof | `bash tests/launcher/test-real.sh` | Pinned `go` first on `PATH`; `docker` reaching a Docker engine at `/var/run/docker.sock` (`ENGINE` names another), with its default bridge network, Compose and BuildKit; `setpriv`, and `sudo -n` or root; the network for the `herdr` image's build, as in the row above. Imports an image that holds only `tests/launcher/standin/`, built here, and runs `internal/launcher` against the engine (#579): create and read back, with mounts; a misspelled setting refused; what the settings allow, tried from inside; no way from inside to the door that Litestream uses (#612); the list and its states; output without input; start by exact ID only. Then it starts the whole of `deploy/runtime/compose.yaml` with made-up users (#597): other users are refused, a pane outlives a killed and a stopped launcher, a permit starts its container once, every service runs without a network, a writable root or a capability, and only the launcher has the engine's socket; a request that names a path is refused, and so is one after a folder above became writable (#593). Pilot's container gets exactly its settings, takes the owner's keys and size, and is there again after a talk or the launcher ended; a Worker's takes no keys (#948). It makes PriFly's folder in `/srv`, and needs `setcap` and GNU `tar`. It removes its containers and image, and fails if a test did not pass. |

The `priflyd` job, exactly these steps in this order. It runs the tests that need the real copying program.

| Suite | Command | Environment |
|---|---|---|
| File-mode enforcement probe | `bash scripts/ci/check-mode-enforcement.sh` | As in the Go suite: before the toolchain install. |
| Modules | `go mod verify` | Checkout; pinned `go` first on `PATH`. |
| Gitleaks install | `bash scripts/live/gitleaks-install.sh --path-file "$GITHUB_PATH" --into "$RUNNER_TEMP/gitleaks"` | As in the Go suite. |
| Program proof | `PRIFLY_GITLEAKS="$RUNNER_TEMP/gitleaks/gitleaks" bash tests/litestream/test-real.sh ./internal/app` | As the product's Litestream tests in the `q13-probe` table; locally `PRIFLY_GITLEAKS` names any `gitleaks` 8.30.1. Runs all tests of `internal/app` against a stand-in for the storage. Fails if one of them is skipped for want of either program. |

## Unprivileged-run precondition

The suites of `design-docs` and of all jobs of `go-checks.yml` but `go` must run as a process that does not
bypass file permission bits. Seven verification cases depend on that, and without it they stop testing anything
while their job still reports success. Two of them are dropped by a bare `continue` in a
table loop whose entries are not subtests, so Go records no skip at all and the log reads
the same whether they ran or not.

| Case | Site | Job |
|---|---|---|
| `TestReadRegular/unreadable` | `internal/bundle/input_test.go` | `go-suite` |
| `TestReadRegular/unreadable-directory` | `internal/bundle/input_test.go` | `go-suite` |
| `TestClaimWorkDir/unremovable leftover` | `internal/bootstrap/decrypt_test.go` | `go-suite` |
| `TestCheckFetched`, `unreadable directory` | `internal/bootstrap/fetch_test.go` | `go-suite` |
| `TestCheckFetched`, `listable but not searchable directory` | `internal/bootstrap/fetch_test.go` | `go-suite` |
| `unreadable directory fails rather than silently skipping documents` | `scripts/docs/test-check-links.sh` | `design-docs` |
| `unreadable docs/process/labels.md fails loudly` | `scripts/process/test-check-readiness.sh` | `design-docs` |

The File-mode enforcement probe row in each Commands table above is what enforces it:
each job builds mode-restricted fixtures as its first step after checkout and fails if
this process can still use them. It is a precondition probe, not a uid comparison, so it
catches a process that bypasses modes through `CAP_DAC_OVERRIDE` as well as one running
as uid 0; that is the shape the two shell self-tests above already use. One probe covers
all seven cases, the two that record no skip included, because every one of the seven is
a privilege test over a mode-restricted fixture. Its limitation: it catches a case that
cannot exercise its permission fixture, not a case that begins skipping for some other
reason.

A local run as root therefore fails on the probe, which is the intent. Run the suites
under an unprivileged uid instead, for example
`setpriv --reuid 65534 --regid 65534 --clear-groups bash scripts/docs/test-check-links.sh`;
for a Go test, build the binary first with `go test -c` and run that binary under the
same `setpriv`, since `go test` itself writes to the module and build caches.

## Lint state

`not installed — review-only` (`command -v markdownlint` → exit `1`;
`command -v markdownlint-cli2` → exit `1`, checked 2026-09-16). No markdown linter is
part of the documented suite or CI; Markdown structure/link correctness is instead covered
by `check-links.sh` and `check-pointers.sh` above. Whether a given machine has one
installed belongs in `*.local.md` guidance.

## Coverage

none — no coverage command or threshold is wired into CI yet; a governing Planning
Baseline still needs to fix a coverage threshold before one becomes required.

## Isolation on a shared host

No shared test service exists yet, and the Go suite starts none. Future tests must use the
`prifly-<issue-or-attempt>-<run-id>` resource prefix, unique ports, and disposable remote
namespaces. A run removes only its own named resources — see
[maintenance.md](maintenance.md).

## Live testing

Environment-specific recipes belong in untracked `*.local.md` guidance (for example
`docs/testing.local.md`); none is committed. The inputs a live check needs, and the
blocker reported when one is missing, are in [validation.md](validation.md).

Add exact Go integration and coverage commands in the same change that makes each real;
keep these tables, `docs-checks.yml`, `go-checks.yml` and the `## CI` step list in
[doc-manifest.md](../doc-manifest.md) in agreement. That agreement is mechanical:
`scripts/docs/check-ci-agreement.sh`, a step of the required `design-docs` job, pairs
each step of `design-docs` and of `go-checks.yml`'s jobs but `go` with its row in the Commands tables above, in order, and fails on any
step or row that is neither paired nor on its written exemption list. Neither a blank line
nor a comment line inside a job's `steps:` block ends its step list, so a step written after
either is read like any other; the checker's header records, with its measurements, what
still ends that list.
The boundary between the two tables the `go-suite` job
pairs against is order-bearing too, so a row moved
from the Go suite table into the qualification table fails even though the two tables
read in sequence are unchanged. A paired step is more than its `run:` line: a step that
carries an `if:`, a `continue-on-error:` or an `env:` key of its own fails, because these
tables assert that every paired step runs and blocks, and nothing else in the repository
reads those keys. The scopes above the step decide the same thing, so the checker reads
them too: the same three keys on the job, a `needs:` on any job but `go`, and an `env:` block at workflow level, fail in
the same way, and a key it recognises at neither scope is an error naming the key rather
than something skipped. The one such key that is live and legitimate on a paired job, the
`env:` block of each job of `go-checks.yml` but `go`, is declared in the checker with its exact
values, so widening it fails. The `go` job is declared whole, and a job of either workflow
that the checker neither pairs nor declares fails. An
exempt step has no documented command, but the paired steps run only because it did, and
they run on what it left behind, so its `if:` and `continue-on-error:` are read as well,
and its `uses:`, `with:`, `run:` and `env:` are compared against the content the checker
declares for that step: an appended line that replaces the extracted toolchain, a changed
checkout `ref:`, and a `PATH` added to the toolchain step's `env:` each fail. That
declaration is what an exempt step carries in place of a row. Where an exempt step sits is
declared as well, because both of those reasons are claims about order: the install is what
puts the pinned `go` on `PATH` for the documented `go` commands below it, and the checkout
is what decides which tree those commands read. Moving either one inside its job fails even
though not one of its bytes changed. An `env:` block is declared by the names it may set
and not by their values, which are pinned by `check-go-digest.sh`
and by the declared `run:` text; the checker's header records what that leaves open.
The checker's header records the exemption list, the rows allowed to document a
`<placeholder>`, the steps whose condition the documents cover, the first step of each
table, the keys each scope may carry, the environment each job may set, the text of the `go` job, the content
each exempt step may carry, the position each exempt step sits at, and the three
classes of normalisation it applies between a table cell and a `run:` line; each of those
lists is load-bearing in both directions to the extent that its entries name something
this tree carries, which the header states list by list, so none can decay into a way of
waving a step through. It fails rather than skipping when it
meets a cell, a step or a key it cannot normalise.
