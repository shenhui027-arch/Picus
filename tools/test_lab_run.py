import runpy
import subprocess
import unittest
from pathlib import Path
from unittest.mock import patch

lab = runpy.run_path(str(Path(__file__).with_name("lab-run.py")))


class LabRunTest(unittest.TestCase):
    def test_failure_and_timeout_retire_only_owned_ids(self):
        ident = "a" * 64
        for failure in [subprocess.CompletedProcess([], 7), subprocess.TimeoutExpired("demo", 2)]:
            with self.subTest(failure=failure), patch.dict(lab["preflight"]) as preflight, \
                    patch("secrets.token_hex", return_value="test"), patch("subprocess.run") as invoke:
                preflight["check"] = lambda budget_mib: "desktop"
                rows = iter([ident + " picus-lab-test-app", "", ""])
                preflight["read"] = lambda *args: next(rows)
                invoke.side_effect = [failure, subprocess.CompletedProcess([], 0)]
                if isinstance(failure, Exception):
                    with self.assertRaises(subprocess.TimeoutExpired):
                        lab["run"](["demo"], 640, 2)
                else:
                    self.assertEqual(lab["run"](["demo"], 640, 2), 7)
                self.assertEqual(invoke.call_args.args[0], ["docker", "--host", "desktop", "rm", "-fv", ident])

    def test_refuses_unrelated_container(self):
        with patch.dict(lab["preflight"], read=lambda *args: "a" * 64 + " picus-rc31-preview"), \
                patch("subprocess.run") as invoke:
            with self.assertRaises(ValueError):
                lab["retire"]("desktop", "test")
            invoke.assert_not_called()
