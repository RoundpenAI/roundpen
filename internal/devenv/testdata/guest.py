import shutil
import sys
import types
import unittest
from pathlib import Path
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
import tools
from tools import ROOT, WORKSPACE, Failure, declarations, digest, main, target


class GuestTests(unittest.TestCase):
    def test_constraints(self):
        self.assertEqual(target("node", ["20", ">=20.10.0 <21"]), "20.10.0")
        self.assertEqual(target("python", ["3.11", ">=3.10,<3.12"]), "3.11")
        self.assertEqual(target("rust", ["nightly-2025-01-01"]), "nightly-2025-01-01")
        with self.assertRaisesRegex(Failure, "conflict"):
            target("go", ["1.22.1", ">=1.24.0"])
        with self.assertRaisesRegex(Failure, "constraint"):
            target("node", ["run-me"])
        self.assertEqual(declarations({}, "python")[0], [("python", [], "")])

    def test_cache(self):
        tools.ARCH = "x86_64"
        tools.BASE = "/nonexistent"

        def provide(folder, name, requested, rules, cn, node):
            calls.append((requested, cn))
            if cn:
                raise Failure("checksum")
            tool = folder / "node"
            tool.write_text("#!/bin/sh\necho v" + requested + "\n")
            tool.chmod(0o700)
            return folder

        calls = []
        tools.install_node = provide
        (WORKSPACE / ".git").mkdir()
        for project, number in [("app", "20.19.0"), ("other", "22.14.0"), ("copy", "20.19.0")]:
            (WORKSPACE / project).mkdir()
            (WORKSPACE / project / ".nvmrc").write_text(number)

        def prepare(project, offline=False):
            req = {
                "repository": ".",
                "prepare": False,
                "offline": offline,
                "mirror": "cn",
                "shim": "test",
            }
            plan = main(req)
            req.update(prepare=True, revision=plan["revision"], projects=[project])
            report = main(req)
            return next(p["tools"][0] for p in report["projects"] if p["path"] == project)

        with (
            patch.object(sys, "platform", "linux"),
            patch.object(shutil, "disk_usage", return_value=types.SimpleNamespace(free=10**10)),
        ):
            self.assertEqual(prepare("app")["status"], "ready")
            self.assertEqual(calls, [("20.19.0", True), ("20.19.0", False)])
            self.assertEqual(prepare("copy", True)["version"], "20.19.0")
            self.assertEqual(prepare("other", True)["error"], "offline")
            self.assertEqual(len(calls), 2)
            self.assertEqual(prepare("other")["version"], "22.14.0")
            self.assertEqual(prepare("app")["version"], "20.19.0")
            self.assertEqual(len(calls), 4)
        self.assertEqual(list((WORKSPACE / "app").iterdir()), [WORKSPACE / "app/.nvmrc"])
        paths = [
            (ROOT / "projects" / digest(str(WORKSPACE / p)) / "node").resolve()
            for p in ("app", "copy", "other")
        ]
        self.assertEqual(paths[0], paths[1])
        self.assertNotEqual(paths[0], paths[2])


unittest.main(argv=["guest"])
