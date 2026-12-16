"""只用模拟的 Windows 和 Docker 输出验证演练预检。"""

import io
import runpy
import unittest
from contextlib import ExitStack, redirect_stdout
from pathlib import Path
from unittest.mock import Mock, patch

lab = runpy.run_path(str(Path(__file__).with_name("lab-preflight.py")))
check = lab["check"]
desktop = '"npipe:////./pipe/dockerDesktopLinuxEngine"'


def memory(available=3072, swap=1024, total=2048):
    return f"MemAvailable: {available * 1024} kB\nSwapFree: {swap * 1024} kB\nSwapTotal: {total * 1024} kB"


class PreflightTest(unittest.TestCase):
    def setUp(self):
        self.read = Mock()
        self.output = io.StringIO()
        stack = ExitStack()
        self.addCleanup(stack.close)
        stack.enter_context(patch.dict(check.__globals__, read=self.read))
        stack.enter_context(redirect_stdout(self.output))

    def test_usage_ignores_limit_and_preserves_missing_samples(self):
        for value, expected in [
            ("1024B", 1 / 1024), ("512KiB", 0.5), ("12.5MiB", 12.5),
            ("1.25GiB", 1280), ("1MB", 1_000_000 / 2**20), ("0B", 0),
        ]:
            with self.subTest(value=value):
                self.assertAlmostEqual(lab["used_mib"](value + " / 16GiB"), expected)
        for value in ["", "-- / 16GiB", "0B / 0B", "-1MiB / 16GiB", "NaNMiB / 16GiB"]:
            with self.subTest(value=value):
                self.assertIsNone(lab["used_mib"](value))

    def test_groups_match_lab_names_without_guessing_versions(self):
        for name, group in [
            ("buildx_buildkit_picus-edge-release0", ("", "shared")),
            ("picus-triage-rc11-preview", ("rc11", "preview")),
            ("picus-triage-rc11-preview-pg", ("rc11", "support")),
            ("picus-rc.12-prom", ("rc12", "support")),
            ("picus-rc12-exporter", ("rc12", "support")),
            ("picus-snapshot-1212-db", ("", "support")),
            ("picus-gate-pg-1234", ("", "support")),
            ("picus-rehearsal-1212-app", ("", "preview")),
            ("picus-qa3-signal-loki", ("", "shared")),
            ("picus-embed-gpu", ("", "shared")),
            ("outside-picus-rc11-preview", ("", "other")),
        ]:
            with self.subTest(name=name):
                self.assertEqual(lab["container_group"](name), group)
        self.assertNotEqual(lab["container_group"]("picus-v0.1.0-rc.11-preview"),
                            lab["container_group"]("picus-v0.1.0-rc.12-preview"))

    def test_inventory_never_bypasses_vm_or_context_guards(self):
        for replies in [
            ["VMware-VMX.EXE"],
            ["", "Ubuntu"],
            ["", "docker-desktop", memory(), '"tcp://remote"'],
        ]:
            with self.subTest(replies=replies), self.assertRaises(ValueError):
                self.read.side_effect = replies
                check(inventory=True)

    def test_default_refuses_pressure_before_docker_and_allows_disabled_swap(self):
        for info in [memory(available=3071), memory(swap=1023)]:
            with self.subTest(info=info), self.assertRaises(ValueError):
                self.read.side_effect = ["", "docker-desktop", info]
                check()
        names = "picus-rc11-preview\npicus-rc12-prom\nprivate-name"
        self.read.side_effect = ["", "docker-desktop", memory(swap=0, total=0), desktop, names]
        check()
        self.assertIn("ps", self.read.call_args.args)
        self.assertNotIn("private-name", self.output.getvalue())
        self.assertFalse(any("rc11" in line and "rc12" in line for line in self.output.getvalue().splitlines()))

    def test_reserves_memory_for_other_projects_before_contacting_docker(self):
        self.read.side_effect = ["", "docker-desktop", memory(available=3583)]
        with self.assertRaisesRegex(ValueError, "3584"):
            check(budget_mib=2048)
        self.assertEqual(self.read.call_count, 3)

    def test_inventory_reports_pressure_after_one_anonymous_snapshot(self):
        stats = "\n".join([
            "picus-rc11-preview\t128MiB / 16GiB",
            "picus-rc12-preview\t2MiB / 16GiB",
            "private-name\t1GiB / 16GiB",
            "another-private-name\t24MiB / 16GiB",
        ])
        self.read.side_effect = ["", "docker-desktop", memory(available=3071), desktop, stats]
        with self.assertRaises(ValueError):
            check(inventory=True)
        self.assertEqual(self.read.call_count, 5)
        self.assertIn("stats", self.read.call_args.args)
        self.assertIn("--no-stream", self.read.call_args.args)
        output = self.output.getvalue()
        self.assertNotIn("private-name", output)
        self.assertIn("1048", output)
        self.assertTrue(any("rc11" in line and "rc12" in line for line in output.splitlines()))

    def test_missing_sample_fails_inventory_even_with_enough_memory(self):
        self.read.side_effect = ["", "docker-desktop", memory(), desktop, "private-name\t-- / --"]
        with self.assertRaises(ValueError):
            check(inventory=True)
        self.assertNotIn("private-name", self.output.getvalue())


if __name__ == "__main__":
    unittest.main()
