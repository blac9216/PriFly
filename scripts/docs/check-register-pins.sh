#!/usr/bin/env bash
# Fails unless every source-register row that restates a pin restates exactly what that pin holds
# (#412). The Go toolchain row is check-go-digest.sh's, and is not read here. Rows, all under
# "### Current dependency inventory" in docs/reference/source-register.md, and their pins:
#   age CLI row: the archive's version and SHA-256 -> VERSION and SHA256 in scripts/live/age-install.sh
#   Litestream row: the archive's version and SHA-256 -> VERSION and SHA256 in
#     scripts/live/litestream-install.sh; the executable's SHA-256 -> litestreamSHA256 in
#     scripts/qualification/early/probe/main.go
#   HerdR row: version, protocol and SHA-256 -> HERDR_VERSION, HERDR_PROTOCOL and HERDR_SHA256 in
#     scripts/qualification/early/launcher/env.sh
#   attempt base image row: image name and index digest -> ATTEMPT_BASE in the same env.sh
#   Codex CLI and Claude Code rows: every version of the package named -> the one exact version in
#     the "dependencies" of scripts/qualification/early/launcher/npm/{codex-cli,claude-code}/package.json
#   Action rows: the commit -> every uses: line in .github/workflows/*.yml and *.yaml. Every uses:
#     line must name owner/repo@<40-hex commit>, and its Action must have exactly one row.
#   Go module rows: each version-and-h1: pair -> that exact line in go.sum, and the version go.mod
#     requires where go.mod names the module. Every module go.mod requires must be named by exactly
#     one row that states its pair. A module row that states no h1: is not checked, and is named in
#     the output.
# Fails closed: a missing file, a missing or repeated row, a missing or repeated pin, or a malformed
# value on either side is a failure, not a pass. Every finding is printed; exit 1 if there is any.
# Restatements this script does not read are listed in docs/process/testing.md's row for it.
set -euo pipefail
ROOT=""
while (($#)); do case "$1" in --root) ROOT="${2:-}"; shift; (($#)) && shift;; --root=*) ROOT="${1#*=}"; shift;; *) echo "usage: $0 --root R" >&2; exit 2;; esac; done
[[ -n "$ROOT" && -d "$ROOT" ]] || { echo "usage: $0 --root R" >&2; exit 2; }

python3 -I - "$ROOT" <<'PY'
import glob, json, os, re, sys

root = sys.argv[1]
errors = []
notes = []

def fail(msg):
    errors.append(msg)

def read(rel):
    p = os.path.join(root, rel)
    if not os.path.isfile(p):
        fail(f"missing {p}")
        return None
    with open(p, encoding="utf-8") as f:
        return f.read()

HEX64 = re.compile(r"[0-9a-f]{64}")
HEX40 = re.compile(r"[0-9a-f]{40}")
SEMVER = re.compile(r"\d+\.\d+\.\d+")
GOVER = re.compile(r"v\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?")
H1 = re.compile(r"[A-Za-z0-9+/]{43}=")
MODPATH = re.compile(r"[a-z0-9-]+(\.[a-z0-9-]+)+(/[A-Za-z0-9._~-]+)+")

# ---- the register's two tables under "### Current dependency inventory" ----
REG = "docs/reference/source-register.md"
rows = []  # (cells, table index)
reg = read(REG)
if reg is not None:
    lines = reg.split("\n")
    heads = [i for i, l in enumerate(lines) if l == "### Current dependency inventory"]
    if len(heads) != 1:
        fail(f"{len(heads)} '### Current dependency inventory' headings in {REG}, not one")
    else:
        table = -1
        for l in lines[heads[0] + 1:]:
            if l.startswith("### "):
                break
            if not l.startswith("|"):
                continue
            if re.fullmatch(r"\|(-+\|)+", l):
                continue
            if not (l.startswith("| ") and l.endswith(" |")):
                fail(f"unreadable table line in {REG}: {l[:70]}")
                continue
            cells = l[2:-2].split(" | ")
            if len(cells) != 5:
                fail(f"table line with {len(cells)} cells, not 5, in {REG}: {l[:70]}")
                continue
            if cells[0] in ("Component", "Tool"):
                table += 1
                continue
            rows.append((cells, table))
        if table != 1:
            fail(f"{table + 1} table headers under '### Current dependency inventory', not 2")

def row(label, prefix):
    hit = [c for c, _ in rows if c[0].startswith(prefix)]
    if len(hit) != 1:
        fail(f"{'no' if not hit else 'more than one'} {label} row in {REG}")
        return None
    return hit[0][1]  # the "Exact identity" cell

def one(label, cell, pattern, what):
    """Exactly one match of pattern (one group per value) in the identity cell, or None."""
    if cell is None:
        return None
    hit = re.findall(pattern, cell)
    if len(hit) != 1:
        fail(f"{'no' if not hit else 'more than one'} {what} in the {label} row")
        return None
    return hit[0]

def count(label, cell, needle, n, what):
    if cell is not None and cell.count(needle) != n:
        fail(f"{cell.count(needle)} {what} in the {label} row, not {n}")

def valid(label, side, what, value, rx):
    if value is None:
        return None
    if not rx.fullmatch(value):
        fail(f"{what} in {side} is malformed: '{value}'")
        return None
    return value

def agree(label, what, rowv, pin, pinside):
    if rowv is None or pin is None:
        return
    if rowv != pin:
        fail(f"{label} row {what} {rowv} != {pinside} {pin}")
    else:
        notes.append(f"{label} row {what} matches {pinside}")

# ---- pins held in shell and Go files ----
def shell_pin(rel, text, name, rx):
    if text is None:
        return None
    assigns = [l for l in text.split("\n")
               if re.match(r"\s*(export\s+|readonly\s+|local\s+|declare\s+(-\S+\s+)*)?" + name + r"\+?=", l)]
    if len(assigns) != 1:
        fail(f"{'no' if not assigns else 'more than one'} {name} assignment in {rel}")
        return None
    m = re.fullmatch(name + r"=(\S*)(\s+#.*)?", assigns[0])
    if not m:
        fail(f"{name} in {rel} is not a plain top-level assignment: '{assigns[0]}'")
        return None
    return valid(name, rel, name, m.group(1), rx)

AGE, LS = "scripts/live/age-install.sh", "scripts/live/litestream-install.sh"
PROBE = "scripts/qualification/early/probe/main.go"
ENV = "scripts/qualification/early/launcher/env.sh"
age_t, ls_t, probe_t, env_t = read(AGE), read(LS), read(PROBE), read(ENV)

# age CLI
cell = row("age CLI", "age CLI (")
count("age CLI", cell, "SHA-256 `", 1, "SHA-256 values")
agree("age CLI", "archive version",
      valid("age CLI", f"the age CLI row", "archive version",
            one("age CLI", cell, r"`age-([^`]*)-linux-amd64\.tar\.gz`", "age-<version>-linux-amd64.tar.gz archive"),
            re.compile(r"v\d+\.\d+\.\d+")),
      shell_pin(AGE, age_t, "VERSION", re.compile(r"v\d+\.\d+\.\d+")), f"{AGE} VERSION")
agree("age CLI", "archive SHA-256",
      valid("age CLI", "the age CLI row", "archive SHA-256", one("age CLI", cell, r"SHA-256 `([^`]*)`", "SHA-256"), HEX64),
      shell_pin(AGE, age_t, "SHA256", HEX64), f"{AGE} SHA256")

# Litestream
cell = row("Litestream", "Litestream (")
count("Litestream", cell, "SHA-256 `", 2, "SHA-256 values")
arch = one("Litestream", cell, r"`litestream-([^`]*)-linux-x86_64\.tar\.gz` SHA-256 `([^`]*)`",
           "litestream-<version>-linux-x86_64.tar.gz archive with its SHA-256")
agree("Litestream", "archive version",
      valid("Litestream", "the Litestream row", "archive version", arch and arch[0], SEMVER),
      shell_pin(LS, ls_t, "VERSION", SEMVER), f"{LS} VERSION")
agree("Litestream", "archive SHA-256",
      valid("Litestream", "the Litestream row", "archive SHA-256", arch and arch[1], HEX64),
      shell_pin(LS, ls_t, "SHA256", HEX64), f"{LS} SHA256")
exe_pin = None
if probe_t is not None:
    defs = [l for l in probe_t.split("\n") if re.search(r"\blitestreamSHA256\s*:?=(?!=)", l)]
    if len(defs) != 1:
        fail(f"{'no' if not defs else 'more than one'} litestreamSHA256 definition in {PROBE}")
    else:
        m = re.fullmatch(r'\s*(const\s+)?litestreamSHA256\s*=\s*"([^"]*)"\s*', defs[0])
        if not m:
            fail(f"litestreamSHA256 in {PROBE} is not a string constant: '{defs[0].strip()}'")
        else:
            exe_pin = valid("Litestream", PROBE, "litestreamSHA256", m.group(2), HEX64)
agree("Litestream", "executable SHA-256",
      valid("Litestream", "the Litestream row", "executable SHA-256",
            one("Litestream", cell, r"executable SHA-256 `([^`]*)`", "executable SHA-256"), HEX64),
      exe_pin, f"{PROBE} litestreamSHA256")

# HerdR
cell = row("HerdR", "HerdR (")
count("HerdR", cell, "SHA-256 `", 1, "SHA-256 values")
agree("HerdR", "version",
      valid("HerdR", "the HerdR row", "version", one("HerdR", cell, r"^([^,]*), protocol ", "leading '<version>, protocol'"), SEMVER),
      shell_pin(ENV, env_t, "HERDR_VERSION", SEMVER), f"{ENV} HERDR_VERSION")
agree("HerdR", "protocol",
      valid("HerdR", "the HerdR row", "protocol", one("HerdR", cell, r"^[^,]*, protocol ([^;,]*);", "leading '<version>, protocol <n>;'"), re.compile(r"\d+")),
      shell_pin(ENV, env_t, "HERDR_PROTOCOL", re.compile(r"\d+")), f"{ENV} HERDR_PROTOCOL")
agree("HerdR", "SHA-256",
      valid("HerdR", "the HerdR row", "SHA-256", one("HerdR", cell, r"SHA-256 `([^`]*)`", "SHA-256"), HEX64),
      shell_pin(ENV, env_t, "HERDR_SHA256", HEX64), f"{ENV} HERDR_SHA256")

# attempt base image
cell = row("attempt base image", "The attempt base image (")
base = shell_pin(ENV, env_t, "ATTEMPT_BASE", re.compile(r"[a-z0-9._/-]+:[A-Za-z0-9._-]+@sha256:[0-9a-f]{64}"))
img = one("attempt base image", cell, r"^`([^`]*)`, index digest `sha256:([^`]*)`", "leading '`<image>`, index digest `sha256:<hex>`'")
count("attempt base image", cell, "sha256:", 1, "sha256: digests")
agree("attempt base image", "image name", img and img[0], base and base.split("@")[0], f"{ENV} ATTEMPT_BASE")
agree("attempt base image", "index digest",
      valid("attempt base image", "the attempt base image row", "index digest", img and img[1], HEX64),
      base and base.split("@sha256:")[1], f"{ENV} ATTEMPT_BASE")

# Codex CLI and Claude Code
for label, prefix, pkg, rel in (
        ("Codex CLI", "Codex CLI (", "@openai/codex", "scripts/qualification/early/launcher/npm/codex-cli/package.json"),
        ("Claude Code", "Claude Code (", "@anthropic-ai/claude-code", "scripts/qualification/early/launcher/npm/claude-code/package.json")):
    cell = row(label, prefix)
    text = read(rel)
    pin = None
    if text is not None:
        try:
            deps = json.loads(text).get("dependencies")
        except (ValueError, AttributeError):
            deps = None
        if not isinstance(deps, dict) or list(deps) != [pkg]:
            fail(f"the dependencies of {rel} are not exactly {pkg}")
        else:
            pin = valid(label, rel, f"{pkg} version", deps[pkg] if isinstance(deps[pkg], str) else repr(deps[pkg]), SEMVER)
    if cell is None:
        continue
    toks = re.findall("`" + re.escape(pkg) + r"(-[a-z0-9-]+)?@([^`]*)`", cell)
    exact = [v for s, v in toks if not s and SEMVER.fullmatch(v)]
    if len(exact) != 1:
        fail(f"{'no' if not exact else 'more than one'} `{pkg}@<version>` in the {label} row")
    elif pin is not None:
        agree(label, f"{pkg} version", exact[0], pin, f"{rel} dependencies")
    if pin is not None:
        for s, v in toks:
            if v != pin and not v.startswith(pin + "-"):
                fail(f"{label} row names `{pkg}{s}@{v}`, not version {pin} ({rel} dependencies)")

# ---- Actions: every uses: line in the workflows against its row's commit ----
uses = {}  # action -> [(where, ref)]
wfs = sorted(glob.glob(os.path.join(root, ".github/workflows/*.yml")) + glob.glob(os.path.join(root, ".github/workflows/*.yaml")))
if not wfs:
    fail(f"no workflow files in {os.path.join(root, '.github/workflows')}")
for p in wfs:
    rel = os.path.relpath(p, root)
    with open(p, encoding="utf-8") as f:
        for n, l in enumerate(f.read().split("\n"), 1):
            if l.lstrip().startswith("#") or not re.search(r"\buses['\"]?\s*:", l):
                continue
            m = re.fullmatch(r"\s*(-\s+)?uses:\s+(\S+?)(\s+#.*)?\s*", l)
            v = m and m.group(2)
            if v and len(v) > 1 and v[0] == v[-1] and v[0] in "'\"":
                v = v[1:-1]
            a = v and re.fullmatch(r"([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)@([0-9a-f]{40})", v)
            if not a:
                fail(f"{rel}:{n}: uses: line is not 'uses: owner/repo@<40-hex commit>': {l.strip()}")
                continue
            uses.setdefault(a.group(1), []).append((f"{rel}:{n}", a.group(2)))
action_rows = {}
for cells, _ in rows:
    m = re.match(r"`([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)`", cells[0])
    if m and cells[1].startswith("Commit `"):
        action_rows.setdefault(m.group(1), 0)
        action_rows[m.group(1)] += 1
for name in sorted(set(uses) | set(action_rows)):
    cell = row(f"`{name}`", f"`{name}` ")
    commit = valid(name, f"the `{name}` row", "commit", one(f"`{name}`", cell, r"Commit `([^`]*)`", "Commit `<hex>`"), HEX40)
    if name not in uses:
        fail(f"no uses: line in .github/workflows/ for `{name}`, which has an inventory row")
        continue
    if commit is None:
        continue
    bad = [(w, r) for w, r in uses[name] if r != commit]
    for w, r in bad:
        fail(f"{w}: uses {name}@{r}, but the `{name}` row names commit {commit}")
    if not bad:
        notes.append(f"`{name}` row commit matches {len(uses[name])} uses: line(s)")

# ---- Go modules ----
gomod, gosum = read("go.mod"), read("go.sum")
req = {}
if gomod is not None:
    block = False
    for l in gomod.split("\n"):
        s = re.sub(r"\s*//.*", "", l).strip()
        if block:
            if s == ")":
                block = False
                continue
            if not s:
                continue
            m = re.fullmatch(r"(\S+)\s+(\S+)", s)
        elif s == "require (":
            block = True
            continue
        elif s.startswith("require"):
            m = re.fullmatch(r"require\s+(\S+)\s+(\S+)", s)
        else:
            continue
        if not m:
            fail(f"unreadable require line in go.mod: '{l.strip()}'")
            continue
        if m.group(1) in req:
            fail(f"go.mod requires {m.group(1)} more than once")
        req[m.group(1)] = m.group(2)
    if block:
        fail("go.mod's require block is not closed")
sums = {}
if gosum is not None:
    for l in gosum.split("\n"):
        if not l:
            continue
        m = re.fullmatch(r"(\S+) (\S+) h1:(\S+)", l)
        if not m:
            fail(f"unreadable go.sum line: '{l}'")
            continue
        if not m.group(2).endswith("/go.mod"):
            sums.setdefault((m.group(1), m.group(2)), []).append(m.group(3))
named = {}  # module -> number of rows naming it; checked -> rows that state its pair
checked = {}
for cells, table in rows:
    if table != 0:
        continue
    mods = [t for t in re.findall(r"`([^`]+)`", cells[0]) if MODPATH.fullmatch(t)]
    if not mods:
        continue
    for m in mods:
        named[m] = named.get(m, 0) + 1
    label = ", ".join(mods)
    nh1 = cells[1].count("`h1:")
    if nh1 == 0:
        notes.append(f"not checked, the row states no h1: {label}")
        continue
    pairs = re.findall(r"`([^`]*)`,? `h1:([^`]*)`", cells[1])
    if len(pairs) != nh1:
        fail(f"the row for {label} states {nh1} h1: values but pairs {len(pairs)} with a version")
        continue
    if len(pairs) != len(mods):
        fail(f"the row for {label} names {len(mods)} modules but states {len(pairs)} version-and-h1: pairs")
        continue
    for mod, (ver, h) in zip(mods, pairs):
        checked[mod] = checked.get(mod, 0) + 1
        if not GOVER.fullmatch(ver):
            fail(f"{mod} version in its row is malformed: '{ver}'")
            continue
        if not H1.fullmatch(h):
            fail(f"{mod} h1: in its row is malformed: 'h1:{h}'")
            continue
        if gosum is not None:
            got = sums.get((mod, ver), [])
            if h not in got:
                fail(f"{mod} row states {ver} h1:{h}, but go.sum has " +
                     (f"h1:{', h1:'.join(got)} for {ver}" if got else f"no line for {mod} {ver}"))
            else:
                notes.append(f"{mod} {ver} h1: matches go.sum")
        if mod in req and req[mod] != ver:
            fail(f"{mod} row states {ver}, but go.mod requires {req[mod]}")
for m, k in sorted(named.items()):
    if k > 1:
        fail(f"{m} is named by {k} inventory rows, not one")
for m in sorted(req):
    if m not in named:
        fail(f"go.mod requires {m}, and no inventory row names it")
    elif m not in checked:
        fail(f"go.mod requires {m}, and its row states no version-and-h1: pair for it")

if errors:
    for e in errors:
        print(f"REGISTER_PIN_MISMATCH: {e}", file=sys.stderr)
    sys.exit(1)
for n in notes:
    print(f"check-register-pins: {n}")
print(f"check-register-pins: {sum(1 for n in notes if not n.startswith('not checked'))} restated pins match")
PY
