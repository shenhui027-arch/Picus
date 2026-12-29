"""Exercise the native archive without creating a Docker daemon or a systemd unit."""

import hashlib
import io
import json
from pathlib import Path
import sys
import tarfile
import tempfile
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "deploy/native"))
import package


def add(archive, name, data):
    entry = tarfile.TarInfo(name)
    entry.size = len(data)
    archive.addfile(entry, io.BytesIO(data))


class NativeRelease(unittest.TestCase):
    def setUp(self):
        work = tempfile.TemporaryDirectory()
        self.addCleanup(work.cleanup)
        self.root = Path(work.name).resolve()
        self.src = self.root / "picus-0.1.5-linux-amd64"
        for path, content in {
            "VERSION": "0.1.5", "EDGE_VERSION": "0.1.5", "LICENSE": "Apache-2.0",
            "BUILD_COMMIT": "a" * 40, "bin/picus": "#!/bin/sh\n", "catalog.d/README.md": "...",
        }.items():
            target = self.src / path
            target.parent.mkdir(parents=True, exist_ok=True)
            target.write_bytes(content.encode())

    def image(self, extra=None):
        layer = io.BytesIO()
        with tarfile.open(fileobj=layer, mode="w") as t:
            add(t, "usr/local/bin/picus", b"\x7fELFplatform")
            add(t, "usr/local/share/picus/skills/health/SKILL.md", b"health")
            for arch in ("amd64", "arm64"):
                add(t, "usr/local/share/picus/edge/picus-edge-linux-" + arch, b"\x7fELFedge")
            add(t, "usr/local/share/picus/edge/EDGE_VERSION", b"0.1.5")
            add(t, "etc/shadow", b"unrelated")
            if extra:
                add(t, extra, b"unexpected")
        (self.src / "images").mkdir()
        with tarfile.open(self.src / "images/picus-0.1.5.tar.gz", "w:gz") as t:
            add(t, "config.json", b'{"os":"linux","architecture":"amd64"}')
            add(t, "layer.tar", layer.getvalue())
            add(t, "manifest.json", json.dumps([{
                "RepoTags": ["picus/picus:0.1.5"], "Config": "config.json", "Layers": ["layer.tar"],
            }]).encode())
        binaries = {"picus": hashlib.sha256(b"\x7fELFplatform").hexdigest()}
        groups = {"platform": ["go:lib@v1"], "web": ["npm:ui@1"], "data": ["data:sample@1"],
                  "platform-image": ["base:platform:1"], "edge-image": ["base:edge:1"]}
        for arch in ("amd64", "arm64"):
            binaries["picus-edge-linux-" + arch] = hashlib.sha256(b"\x7fELFedge").hexdigest()
            groups["edge-" + arch] = ["go:edge@v1"]
        (self.src / package.MANIFEST).write_text(json.dumps({
            "version": "0.1.5", "arch": "amd64", "binaries": binaries, "groups": groups,
            "images": {"db:1": {}}, "external": [], "licenses": {"npm:ui@1": "MIT", "data:sample@1": "MIT"},
        }))
        (self.src / "SHA256SUMS").write_text("".join(
            "{}  {}\n".format(package.digest(f), f.relative_to(self.src).as_posix())
            for f in self.src.rglob("*") if f.is_file()))

    def test_package_and_permissions(self):
        self.image()
        package.build(self.src)
        name = "picus-0.1.5-native-linux-amd64"
        result = self.root / (name + ".tar.gz")
        self.assertEqual(Path(str(result) + ".sha256").read_text().split()[0], package.digest(result))
        with tarfile.open(result) as t:
            for line in t.extractfile(name + "/SHA256SUMS").read().decode().splitlines():
                sha, f = line.split("  ")
                self.assertEqual(hashlib.sha256(t.extractfile(name + "/" + f).read()).hexdigest(), sha)
            for f in ("bin/picus", "bin/picus-server", "lib/edge/picus-edge-linux-arm64"):
                self.assertEqual(t.getmember(name + "/" + f).mode, 0o755)
            self.assertNotIn(name + "/etc/shadow", t.getnames())
            self.assertNotIn(name + "/conf/application.yaml", t.getnames())
            inventory = json.load(t.extractfile(name + "/" + package.MANIFEST))
            self.assertEqual(inventory["images"], {})
            self.assertNotIn("platform-image", inventory["groups"])
            self.assertIn("PostgreSQL / pgvector", inventory["external"])
        with self.assertRaises(FileExistsError):
            package.build(self.src)

    def test_reject_path_escape(self):
        self.image("usr/local/share/picus/skills/../../../../escape")
        with self.assertRaises(ValueError):
            package.build(self.src)
        self.assertFalse((self.root / "escape").exists())

    def test_reject_tampered_cli(self):
        self.image()
        (self.src / "bin/picus").write_bytes(b"changed")
        with self.assertRaises(ValueError):
            package.build(self.src)


if __name__ == "__main__":
    unittest.main()
