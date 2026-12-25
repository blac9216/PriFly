#!/usr/bin/env bash
# Prints what the kernel enforces on, and counts for, the cgroup v2 group a process is in (#441), as one line of
# JSON read from the host's /proc and /sys/fs/cgroup, never from inside a container:
#   t (epoch ms), pid, cgroup; path: the group and each ancestor below the root with its own cpu.max, memory.max,
#   memory.swap.max and pids.max (null where the group has no such file); effective: the smallest of each on that path, as cpus
#   (quota over period), memory, swap (bytes) and pids, null for no limit; usage: the group's own cpu.stat,
#   memory.current, memory.peak, memory.events, pids.current, pids.peak and pids.events;
#   disk, with --disk PATH: PATH's file system, its size and used bytes;
#   named, with --named GLOB...: for each GLOB, every process on the host with an argument whose last path component
#   matches it, as its pid and whether it is in this group (or below it).
# It prints no command line and no environment.
# Usage: cgroup.sh PID [--disk PATH] [--named GLOB...]
# Exit: 0; 1 a file could not be read, or the host is not cgroup v2; 2 usage.
set -euo pipefail
[[ "${1:-}" =~ ^[1-9][0-9]*$ ]] || { echo "usage: cgroup.sh PID [--disk PATH] [--named GLOB...]" >&2; exit 2; }
exec python3 -I -c 'import fnmatch, json, os, sys, time
pid, args, disk, names = int(sys.argv[1]), sys.argv[2:], None, []
if args[:1] == ["--disk"] and len(args) > 1: disk, args = args[1], args[2:]
if args[:1] == ["--named"]: names, args = args[1:], []
if args: sys.exit(2)
ROOT = "/sys/fs/cgroup"
def group(p):
    with open(f"/proc/{p}/cgroup") as f: lines = f.read().splitlines()
    if len(lines) != 1 or not lines[0].startswith("0::/"): raise OSError(f"process {p} is not in a cgroup v2 hierarchy alone")
    return lines[0][3:]
def read(g, n):
    with open(f"{ROOT}{g}/{n}") as f: return f.read().strip()
def number(s): return None if s == "max" else int(s)
def cpus(s):
    q, p = s.split()
    return None if q == "max" else int(q) / int(p)
def table(s): return {k: int(v) for k, v in (l.split() for l in s.splitlines())}
def smallest(vs): return min((v for v in vs if v is not None), default=None)
LIMITS = {"cpus": ("cpu.max", cpus), "memory": ("memory.max", number), "swap": ("memory.swap.max", number), "pids": ("pids.max", number)}
try:
    g = group(pid)
    if g == "/": raise OSError(f"process {pid} is in the root cgroup")
    path, at = [], g
    while at != "/":
        row = {"cgroup": at}
        for f, _ in LIMITS.values():
            try: row[f] = read(at, f)
            except FileNotFoundError:
                if at == g: raise
                row[f] = None
        path.append(row); at = os.path.dirname(at)
    out = {"t": time.time_ns() // 10**6, "pid": pid, "cgroup": g, "path": path,
           "effective": {k: smallest(p(r[f]) for r in path if r[f] is not None) for k, (f, p) in LIMITS.items()},
           "usage": {**{f: table(read(g, f)) for f in ("cpu.stat", "memory.events", "pids.events")},
                     **{f: number(read(g, f)) for f in ("memory.current", "memory.peak", "pids.current", "pids.peak")}}}
    if disk:
        s = os.statvfs(disk); out["disk"] = {"path": disk, "size": s.f_blocks * s.f_frsize, "used": (s.f_blocks - s.f_bfree) * s.f_frsize}
except (OSError, ValueError) as e: sys.exit(f"cgroup: {e}")
if names:
    out["named"] = {n: [] for n in names}
    for p in (int(d) for d in os.listdir("/proc") if d.isdigit()):
        try:
            with open(f"/proc/{p}/cmdline", "rb") as f: argv = f.read().decode(errors="replace").split("\0")
            for n in names:
                if p != os.getpid() and any(fnmatch.fnmatchcase(os.path.basename(a), n) for a in argv):
                    out["named"][n].append({"pid": p, "inside": (group(p) + "/").startswith(g + "/")})
        except OSError: pass  # it ended meanwhile
print(json.dumps(out, separators=(",", ":")))' "$@"
