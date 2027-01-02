"""Compare warm Gust builds or explicitly enrolled worker handshakes."""

import argparse
import hashlib
import json
import math
import os
import re
import shutil
import subprocess
import sys
from pathlib import Path
from statistics import median
from tempfile import TemporaryDirectory
from time import perf_counter_ns

DIRECTIONS = ("north", "east", "south", "west")
WORKER = re.compile(r"gust-[a-zA-Z0-9][a-zA-Z0-9_.-]{0,57}")
HOST = re.compile(r"([a-zA-Z0-9][a-zA-Z0-9_.-]*@)?[a-zA-Z0-9][a-zA-Z0-9_.-]*")
SORTIE = re.compile(r"[a-zA-Z0-9_./][a-zA-Z0-9_./+-]*")


def executable(name, role):
    found = shutil.which(name)
    if not found:
        raise ValueError(f"{role} executable unavailable")
    return str(Path(found).resolve(strict=True))


def environment(work, zig):
    home, runtime = work / "home", work / "runtime"
    home.mkdir(mode=0o700)
    runtime.mkdir(mode=0o700)
    # Never inherit desktop connections, SSH credentials or worker settings.
    return {
        "PATH": os.defpath,
        "HOME": str(home),
        "XDG_RUNTIME_DIR": str(runtime),
        "LC_ALL": "C",
        "NO_COLOR": "1",
        "GUST_ZIG": zig,
        "GUST_CACHE_DIR": str(work / "gust"),
        "GUST_CONFIG": str(work / "workers.json"),
        "GUST_WORKERS": "off",
        "ZIG_GLOBAL_CACHE_DIR": str(work / "zig"),
    }


def unique_fields(items):
    fields = dict(items)
    if len(fields) != len(items):
        raise ValueError("duplicate worker configuration field")
    return fields


def live_environment(work, zig, path):
    # Validate before executing *any* program. Freeze the selection so a
    # change to the user's config cannot redirect an in-progress experiment.
    if not path.is_absolute() or path.is_symlink() or not path.is_file():
        raise ValueError("--live-workers requires an absolute, regular config file")
    if path.stat().st_size > 1 << 20:
        raise ValueError("worker configuration too large")
    try:
        cfg = json.loads(
            path.read_text(encoding="utf-8"), object_pairs_hook=unique_fields
        )
    except (ValueError, RecursionError):
        raise ValueError("invalid worker configuration JSON") from None
    if not isinstance(cfg, dict) or cfg.keys() - {"workers", "via", "sortie"}:
        raise ValueError("invalid worker configuration fields")
    names = cfg.get("workers")
    if (
        not isinstance(names, list)
        or not names
        or not all(isinstance(n, str) and WORKER.fullmatch(n) for n in names)
        or len(set(names)) != len(names)
    ):
        raise ValueError("expected a nonempty list of distinct gust- sessions")
    for field, pattern in (("via", HOST), ("sortie", SORTIE)):
        value = cfg.get(field, "")
        if not isinstance(value, str) or (value and not pattern.fullmatch(value)):
            raise ValueError("invalid worker route")
    env = environment(work, zig)
    del env["GUST_WORKERS"]
    # Measure cold connections even after a warm-up, within the private runtime.
    env["GUST_KEEPALIVE"] = "off"
    # The real SSH client and Sortie need their login and session directories.
    # Keep both compiler caches private and never inherit Gust overrides.
    for key in (
        "HOME",
        "PATH",
        "SSH_AUTH_SOCK",
        "SORTIE_SSH_KEY",
        "XDG_CONFIG_HOME",
        "XDG_DATA_HOME",
        "XDG_STATE_HOME",
    ):
        if key in os.environ:
            env[key] = os.environ[key]
    snapshot = Path(env["GUST_CONFIG"])
    with snapshot.open("x", encoding="utf-8") as f:
        json.dump(cfg, f)
    snapshot.chmod(0o600)
    return env, set(names)


def worker_check(binary, cwd, env, names, version):
    start = perf_counter_ns()
    p = subprocess.run(
        [binary, "workers", "check"],
        cwd=cwd,
        env=env,
        stdin=subprocess.DEVNULL,
        capture_output=True,
        check=False,
        timeout=270,
    )
    # subprocess.run waits for process exit and pool shutdown. Validate all
    # rows outside the timed region, including both untimed warm-ups.
    elapsed = perf_counter_ns() - start
    if p.returncode:
        raise ValueError(f"workers check failed with exit {p.returncode}")
    lines = p.stdout.decode("ascii").splitlines()
    if not lines or lines[0].split() != ["WORKER", "STATUS", "COMPILER"]:
        raise ValueError("expected workers check header")
    seen = set()
    fingerprints = set()
    for line in lines[1:]:
        row = line.split()
        if (
            len(row) != 5
            or row[0] not in names
            or row[0] in seen
            or row[1:4] != ["ready", "Zig", version]
            or not re.fullmatch(r"[0-9a-f]{12}", row[4])
        ):
            raise ValueError("unexpected worker, status or compiler")
        seen.add(row[0])
        fingerprints.add(row[4])
    if seen != names or len(fingerprints) != 1:
        raise ValueError("incomplete fleet or inconsistent compiler fingerprints")
    return elapsed, fingerprints.pop()


def fixture(work):
    project = work / "project"
    (project / "src").mkdir(parents=True)
    example = Path("examples/zig")
    files = ["build.zig", "src/compass.zig"]
    files.extend(f"src/{name}.{ext}" for name in DIRECTIONS for ext in ("txt", "zig"))
    for rel in files:
        src = example / rel
        if not src.is_file() or src.is_symlink():
            raise ValueError(
                "expected the authored examples/zig fixture in the Gust checkout"
            )
        shutil.copyfile(src, project / rel)
    (project / "unit.zig").write_text("export fn unit() usize {return 42;}\n")
    return project


def run_one(binary, cwd, env, command, files, warming=False):
    argv = [binary, "--local", "--trace=json", "zig", *command]
    start = perf_counter_ns()
    p = subprocess.run(
        argv,
        cwd=cwd,
        env=env,
        capture_output=True,
        check=False,
        timeout=240 if warming else 30,
    )
    elapsed = perf_counter_ns() - start
    if p.returncode:
        raise ValueError(f"{command[0]} failed with exit {p.returncode}")
    records = [
        json.loads(line) for line in p.stderr.splitlines() if line.startswith(b"{")
    ]
    # Zig 0.17 compiles build.zig before the first project action. The
    # script has a separate cache and does not count toward summary hits.
    if (
        warming
        and command[0] == "build"
        and records
        and records[0].get("event") == "script"
        and records[0].get("name") == "configurer"
        and records[0].get("command") == "build-exe"
    ):
        records = records[1:]
    if len(records) != len(files) + 1 or records[-1].get("event") != "summary":
        raise ValueError("expected one JSON trace per action followed by a summary")
    allowed = ("local", "hit") if warming else ("hit",)
    if any(e.get("event") not in allowed for e in records[:-1]):
        raise ValueError("unexpected compilation, fallback or remote action")
    if not warming and records[-1].get("hits") != len(files):
        raise ValueError("cache-hit count differs from the expected graph")
    keys = sorted((e["name"], e["key"]) for e in records[:-1])
    if len({key for _, key in keys}) != len(files):
        raise ValueError("expected distinct compiler actions")
    # Output verification is deliberately outside the timed interval.
    digests = []
    for rel in files:
        output = cwd / rel
        if not output.is_file() or output.is_symlink() or not output.stat().st_size:
            raise ValueError("missing or invalid artifact")
        digests.append(hashlib.sha256(output.read_bytes()).digest())
    return elapsed, (keys, digests)


def compare(binaries, cwd, env, samples, command, files):
    reference = None
    for binary in binaries:
        run_one(binary, cwd, env, command, files, warming=True)
        _, state = run_one(binary, cwd, env, command, files)
        if reference is not None and reference != state:
            raise ValueError("different action keys or artifact bytes after warm-up")
        reference = state

    def measure(binary):
        elapsed, state = run_one(binary, cwd, env, command, files)
        if state != reference:
            raise ValueError("action keys or artifact bytes changed during measurement")
        return elapsed

    return paired(binaries, samples, command[0], measure)


def compare_workers(binaries, cwd, env, names, version, samples):
    reference = None

    def measure(binary):
        nonlocal reference
        elapsed, fingerprint = worker_check(binary, cwd, env, names, version)
        if reference is None:
            reference = fingerprint
        elif reference != fingerprint:
            raise ValueError("compiler fingerprint changed between worker checks")
        return elapsed

    for binary in binaries:
        measure(binary)
    return paired(binaries, samples, "workers", measure)


def paired(binaries, samples, workload, measure):
    times = [[], []]
    for i in range(samples):
        for index in (0, 1) if i % 2 == 0 else (1, 0):
            times[index].append(measure(binaries[index]))
    deltas = [a - b for a, b in zip(*times)]
    for label, values in zip(("baseline", "candidate"), times):
        p95 = sorted(values)[math.ceil(0.95 * samples) - 1]
        print(
            f"{workload:<12} {label:<11} {median(values) / 1e6:11.3f} {p95 / 1e6:10.3f}"
        )
    wins = sum(delta > 0 for delta in deltas)
    print(
        f"  Paired median saving {median(deltas) / 1e6:.3f} ms   Candidate faster in {wins}/{samples} pairs\n"
    )
    return {"baseline_ns": times[0], "candidate_ns": times[1], "candidate_wins": wins}


def main():
    parser = argparse.ArgumentParser(
        description="Compare warm local Zig builds or opt in to live worker checks.",
        allow_abbrev=False,
        formatter_class=argparse.RawDescriptionHelpFormatter,
        epilog="""WORKLOADS
  Default        Verify warm local builds with all workers disabled.
  Live workers   Time startup through shutdown for workers check.
                 No project sources are sent. Both binaries must confirm
                 the same enrolled sessions and compiler on every run.

EXAMPLES
  scripts/headless.sh uv run --offline --no-project scripts/compare-builds.py \\
      bin/gust-a bin/gust-b
  scripts/headless.sh uv run --offline --no-project scripts/compare-builds.py \\
      bin/gust-a bin/gust-b --zig zig16
  scripts/headless.sh uv run --offline --no-project scripts/compare-builds.py \\
      bin/gust-a bin/gust-b --live-workers "$PWD/workers.json"
""",
    )
    parser.add_argument("baseline", help="original Gust executable")
    parser.add_argument("candidate", help="proposed Gust executable")
    parser.add_argument("--zig", default="zig", help="Zig 0.17.1 or 0.16.0 executable")
    parser.add_argument(
        "--samples", type=int, help="pairs per workload (80 local, 8 live)"
    )
    parser.add_argument(
        "--live-workers",
        type=Path,
        metavar="CONFIG",
        help="check enrolled workers using an absolute config file",
    )
    parser.add_argument(
        "--out", type=Path, help="save checked samples in a new JSON file"
    )
    options = parser.parse_args()
    if options.samples is None:
        options.samples = 8 if options.live_workers else 80
    if not 1 <= options.samples <= 10000:
        parser.error("--samples must be between 1 and 10000")
    if options.out and (
        options.out.exists()
        or options.out.is_symlink()
        or not options.out.parent.is_dir()
    ):
        parser.error("--out must be a new file in an existing directory")
    binaries = [
        executable(options.baseline, "baseline"),
        executable(options.candidate, "candidate"),
    ]
    zig = executable(options.zig, "Zig")
    with TemporaryDirectory(prefix="gust-pair-") as tmp:
        work = Path(tmp).resolve()
        if options.live_workers:
            env, names = live_environment(work, zig, options.live_workers)
            # Zig reports a relative global_cache_dir when the cache is
            # inside cwd. Keep the empty check directory beside both caches.
            cwd = work / "check"
            cwd.mkdir(mode=0o700)
        else:
            env = environment(work, zig)
            cwd = fixture(work)
        version = subprocess.run(
            [zig, "version"],
            cwd=cwd,
            env=env,
            capture_output=True,
            check=False,
            timeout=10,
        )
        v = version.stdout.decode().strip()
        if version.returncode or v not in ("0.17.1", "0.16.0"):
            raise ValueError("expected Zig 0.17.1 or 0.16.0")
        if options.live_workers:
            print(f"WORKER CHECK   {len(names)} workers   {options.samples} pairs\n")
        else:
            print(f"WARM CACHE   Zig {v}   {options.samples} pairs per workload\n")
        print(f"{'WORKLOAD':<12} {'BUILD':<11} {'MEDIAN ms':>11} {'P95 ms':>10}")
        if options.live_workers:
            result = {"worker_count": len(names), "samples": options.samples}
            result["workers"] = compare_workers(
                binaries, cwd, env, names, v, options.samples
            )
        else:
            result = {"zig": v, "samples": options.samples}
            flags = (
                ["-Doptimize=small", "--seed=0x3a"]
                if v == "0.17.1"
                else ["-Doptimize=ReleaseSmall", "--seed", "0x3a"]
            )
            obj_opt = "-Osmall" if v == "0.17.1" else "-OReleaseSmall"
            result["build"] = compare(
                binaries,
                cwd,
                env,
                options.samples,
                ["build", "-j4", *flags],
                [f"zig-out/bin/{n}" for n in DIRECTIONS],
            )
            result["build-obj"] = compare(
                binaries,
                cwd,
                env,
                options.samples,
                ["build-obj", "unit.zig", obj_opt, "-femit-bin=unit.o"],
                ["unit.o"],
            )
    if options.out:
        with options.out.open("x", encoding="utf-8") as out:
            json.dump(result, out)
            out.write("\n")


if __name__ == "__main__":
    try:
        main()
    except subprocess.TimeoutExpired:
        sys.exit("compare-builds: timed out")
    except (OSError, KeyError, ValueError) as exc:
        # Never include environment values, command lines or private paths.
        detail = str(exc) if type(exc) is ValueError else type(exc).__name__
        sys.exit(f"compare-builds: {detail}")
