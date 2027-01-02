"""Offline CLI regression tests. Replace every subprocess and the timing clock."""

import io
import json
import os
import runpy
import subprocess
import sys
import unittest
from contextlib import redirect_stderr, redirect_stdout
from pathlib import Path
from tempfile import TemporaryDirectory
from unittest.mock import patch

SCRIPT = Path(__file__).resolve().with_name("compare-builds.py")
CONFIG = {"workers": ["gust-private-a", "gust-private-b"], "via": "private-relay"}
FINGERPRINT = "abcdef123456"


class CompareBuilds(unittest.TestCase):
    def setUp(self):
        folder = TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.root = Path(folder.name).resolve()
        self.config = self.root / "fleet.json"
        self.config.write_text(json.dumps(CONFIG))
        self.live = ["--live-workers", str(self.config)]
        self.out = self.root / "samples.json"
        for exe in ("a", "b", "zig"):
            (self.root / exe).touch(mode=0o700)

    def fake_cli(self, argv, *, env, cwd, **kwargs):
        exe = Path(argv[0]).name
        self.calls.append(exe)
        self.clock += {"a": 20, "b": 10, "zig": 1}[exe]
        self.assertEqual(Path(env["GUST_ZIG"]), self.root / "zig")
        self.assertEqual(Path(env["ZIG_GLOBAL_CACHE_DIR"]).parent, cwd.parent)
        self.assertEqual(Path(env["GUST_CACHE_DIR"]).parent, cwd.parent)
        self.assertNotIn("private-override", env.values())
        if self.is_live:
            self.assertNotIn("GUST_WORKERS", env)
            self.assertEqual(env["GUST_KEEPALIVE"], "off")
            self.assertEqual(env["SSH_AUTH_SOCK"], "private-socket")
            self.assertFalse(any(cwd.iterdir()))
            snapshot = Path(env["GUST_CONFIG"])
            self.assertEqual(snapshot.parent, cwd.parent)
            self.assertEqual(snapshot.stat().st_mode & 0o777, 0o600)
            self.assertEqual(json.loads(snapshot.read_text()), CONFIG)
        else:
            self.assertEqual(env["GUST_WORKERS"], "off")
            self.assertNotIn("SSH_AUTH_SOCK", env)
            self.assertTrue((cwd / "build.zig").is_file())
        if exe == "zig":
            self.assertEqual(argv[1:], ["version"])
            return subprocess.CompletedProcess(argv, 0, b"0.17.1\n", b"")

        fault = self.faults.get(len(self.calls))
        if fault == "timeout":
            raise subprocess.TimeoutExpired(argv, 270, stderr=b"private-note")
        if self.is_live:
            self.assertEqual(argv[1:], ["workers", "check"])
            self.assertEqual(kwargs["stdin"], subprocess.DEVNULL)
            names = CONFIG["workers"]
            rows = [f"{n} ready Zig 0.17.1 {FINGERPRINT}\n" for n in names]
            data = "WORKER STATUS COMPILER\n" + "".join(
                rows if exe == "a" else rows[::-1]
            )
            if isinstance(fault, tuple):
                data = data.replace(*fault)
            return subprocess.CompletedProcess(
                argv, int(fault == "exit"), data.encode(), b"private-note"
            )

        self.assertEqual(argv[1:4], ["--local", "--trace=json", "zig"])
        files = {
            "build": [f"zig-out/bin/{n}" for n in ("north", "east", "south", "west")],
            "build-obj": ["unit.o"],
        }[argv[4]]
        if argv[4] == "build":
            self.assertIn("-Doptimize=small", argv)
        else:
            self.assertIn("-Osmall", argv)
        events = []
        for name in files:
            path = cwd / name
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_bytes(b"changed" if fault == "bytes" else b"cached")
            events.append({"event": "hit", "name": name, "key": name})
        if fault == "key":
            events[0]["key"] = "private-other"
        if fault == "miss":
            events[0]["event"] = "local"
        if fault in ("script", "twice"):
            script = {"event": "script", "name": "configurer", "command": "build-exe"}
            events.insert(0, script)
            if fault == "twice":
                events.insert(0, script)
        events.append({"event": "summary", "hits": len(files)})
        trace = "\n".join(map(json.dumps, events))
        return subprocess.CompletedProcess(argv, 0, b"", trace.encode())

    def invoke(self, *args, error=None, faults=None):
        self.is_live = "--live-workers" in args
        self.clock, self.calls, self.faults = 0, [], faults or {}
        expected = set(self.root.iterdir())
        if not error:
            expected.add(self.out)
        argv = [str(self.root / n) for n in ("a", "b")]
        argv.extend(["--zig", str(self.root / "zig"), "--out", str(self.out), *args])
        keys = (
            "GUST_WORKERS",
            "GUST_VIA",
            "GUST_SORTIE",
            "GUST_CONFIG",
            "GUST_WORKER_BIN",
            "GUST_KEEPALIVE",
        )
        env = dict.fromkeys(keys, "private-override")
        env["SSH_AUTH_SOCK"] = "private-socket"
        log = io.StringIO()
        with (
            patch.object(sys, "argv", [str(SCRIPT), *argv]),
            patch.dict(os.environ, env, clear=True),
            patch("tempfile.tempdir", str(self.root)),
            patch.object(subprocess, "run", self.fake_cli),
            patch("time.perf_counter_ns", lambda: self.clock),
            redirect_stdout(log),
            redirect_stderr(log),
        ):
            if error:
                with self.assertRaises(SystemExit) as caught:
                    runpy.run_path(str(SCRIPT), run_name="__main__")
                self.assertTrue(caught.exception.code)
                print(caught.exception.code)
                self.assertIn(error, log.getvalue())
            else:
                runpy.run_path(str(SCRIPT), run_name="__main__")
        self.assertEqual(set(self.root.iterdir()), expected)
        output = self.out.read_text() if self.out.exists() else ""
        for secret in (str(self.root), "private-", FINGERPRINT):
            self.assertNotIn(secret, log.getvalue() + output)
        if not error:
            return json.loads(output)

    def test_local_hits(self):
        result = self.invoke("--samples", "2", faults={2: "script"})
        self.assertEqual(self.calls, ["zig"] + list("aabbabba") * 2)
        for command in ("build", "build-obj"):
            self.assertEqual(result[command]["baseline_ns"], [20, 20])
            self.assertEqual(result[command]["candidate_ns"], [10, 10])
            self.assertEqual(result[command]["candidate_wins"], 2)

    def test_live_default_pairs(self):
        result = self.invoke(*self.live)
        self.assertEqual(self.calls, ["zig"] + list("ab" + "abba" * 4))
        self.assertEqual(result["worker_count"], 2)
        self.assertEqual(result["samples"], 8)
        self.assertEqual(result["workers"]["candidate_wins"], 8)

    def test_only_one_script_during_graph_warmup(self):
        for at, fault in ((2, "twice"), (6, "script"), (10, "script")):
            with self.subTest(at=at):
                self.invoke(
                    "--samples", "2", error="one JSON trace", faults={at: fault}
                )

    def test_reject_invalid_config_before_zig(self):
        link = self.root / "linked.json"
        link.symlink_to(self.config)
        for path in (os.path.relpath(self.config), str(link)):
            self.invoke("--live-workers", path, error="absolute")
            self.assertEqual(self.calls, [])
        for raw in (
            "{",
            "[]",
            '{"workers":[]}',
            '{"workers":["other-session"]}',
            '{"workers":["gust-a","gust-a"]}',
            '{"workers":["gust-a"],"via":"-oBad"}',
            '{"workers":["gust-a"],"sortie":"sortie;bad"}',
            '{"workers":["gust-a"],"unknown":true}',
            '{"workers":[],"workers":["gust-a"]}',
        ):
            with self.subTest(config=raw):
                self.config.write_text(raw)
                self.invoke(*self.live, error="compare-builds:")
                self.assertEqual(self.calls, [])

    def test_preserve_output(self):
        self.out.write_text("original")
        self.invoke(*self.live, error="--out must be a new file")
        self.assertEqual(self.calls, [])
        self.assertEqual(self.out.read_text(), "original")

    def test_failed_checks_discard_samples(self):
        for at, fault, message in (
            (2, "exit", "exit 1"),
            (3, ("ready", "offline"), "unexpected worker"),
            (3, ("0.17.1", "0.16.0"), "unexpected worker"),
            (3, ("gust-private-b", "gust-private-a"), "unexpected worker"),
            (3, (f"gust-private-a ready Zig 0.17.1 {FINGERPRINT}\n", ""), "incomplete"),
            (3, (FINGERPRINT, "123456abcdef", 1), "inconsistent"),
            (4, (FINGERPRINT, "123456abcdef"), "fingerprint changed"),
            (5, "timeout", "timed out"),
        ):
            with self.subTest(fault=fault):
                self.invoke(*self.live, error=message, faults={at: fault})
                self.assertEqual(len(self.calls), at)
        for fault, message in (
            ("bytes", "artifact bytes"),
            ("key", "action keys"),
            ("miss", "unexpected compilation"),
        ):
            with self.subTest(fault=fault):
                self.invoke(error=message, faults={6: fault})


if __name__ == "__main__":
    unittest.main()
