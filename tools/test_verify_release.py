"""Only offline fixtures. No GitHub writes, credentials or real release files."""

import hashlib
import io
import json
from pathlib import Path
import subprocess
import tarfile
import tempfile
import unittest
from unittest.mock import patch
import zipfile

from verify_release import check_unused, digest, verify_assets, verify_release


class ReleaseCheck(unittest.TestCase):
    def test_only_the_pinned_stable_version_may_reach_github(self):
        commit = "b" * 40
        for tag in ("v1.2.3", "v1.2.3-rc.1", "v1.2.4-0.local.9", "v1.2.4"):
            with self.subTest(tag=tag), patch("verify_release.run", side_effect=[commit, "1.2.3"]) as git, \
                    patch("verify_release.verify_assets", return_value={"tag": tag}) as assets, \
                    patch("verify_release.check_unused") as remote:
                if tag == "v1.2.3":
                    self.assertEqual(verify_release("record", "org/project")["tag"], tag)
                    remote.assert_called_once_with("org/project", tag)
                else:
                    with self.assertRaisesRegex(ValueError, "目标版本"):
                        verify_release("record", "org/project")
                    remote.assert_not_called()
                git.assert_called_with("git", "show", commit + ":tools/release-version")
                assets.assert_called_once_with("record", commit)

    def test_existing_and_inaccessible_releases_stop_preflight(self):
        def check(responses):
            with patch("verify_release.run", side_effect=responses):
                check_unused("org/project", "v1.2.3")

        check(["", "true", "refs/tags/v1.2.30", "v1.2.30\nv1.2.2"])
        for answers in (["v1.2.3"], ["", "false"], ["", "true", "refs/tags/v1.2.3"],
                        ["", "true", "", "v1.2.4\nv1.2.3"]):
            with self.subTest(answers=answers), self.assertRaises(ValueError):
                check(answers)
        with self.assertRaises(subprocess.CalledProcessError):
            check(["", "true", "", subprocess.CalledProcessError(1, "gh")])

    def test_only_matching_builds_and_checksums_are_accepted(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            name = "picus-1.2.3-linux-amd64"
            record = root / (name + ".release.json")
            platform = root / (name + ".tar.gz")
            native = root / "picus-1.2.3-native-linux-amd64.tar.gz"
            edge = root / "picus-edge-1.2.3-oci.tar"
            notices = root / "picus-1.2.3-NOTICES.zip"
            commit = "a" * 40

            def checksum(p):
                (root / (p.name + ".sha256")).write_text(digest(p) + "  " + p.name + "\n")

            def package(p, revision, *, arch="amd64", missing=False, corrupt=False):
                files = {"VERSION": "1.2.3", "EDGE_VERSION": "1.2.3", "BUILD_COMMIT": revision,
                         "install.sh": "installer", "bin/picus": "cli"}
                if p == platform:
                    files.update({"images/picus-1.2.3.tar.gz": "image", "edge/" + edge.name: "edge"})
                else:
                    files["NATIVE"] = arch
                    if not missing:
                        files["bin/picus-server"] = "server"
                sums = "".join(hashlib.sha256(value.encode()).hexdigest() + "  " + key + "\n"
                               for key, value in files.items())
                files["SHA256SUMS"] = sums
                if corrupt:
                    files["bin/picus-server"] = "changed"
                with tarfile.open(p, "w:gz") as tar:
                    for key, value in files.items():
                        info = tarfile.TarInfo(p.name[:-7] + "/" + key)
                        info.size = len(value)
                        tar.addfile(info, io.BytesIO(value.encode()))
                checksum(p)
                return sums

            sums = package(platform, commit)
            package(native, commit)
            edge.write_bytes(b"edge")
            checksum(edge)
            with zipfile.ZipFile(notices, "w") as z:
                z.writestr("NOTICE", "notices")
            checksum(notices)
            data = {"version": "1.2.3", "arch": "amd64", "commit": commit,
                    "archive_digest": "sha256:" + digest(platform),
                    "manifest_digest": "sha256:" + hashlib.sha256(sums.encode()).hexdigest()}
            record.write_text(json.dumps({**data, "manifest_digest": "sha256:" + "c" * 64}))
            with self.assertRaisesRegex(ValueError, "清单"):
                verify_assets(record, commit)
            record.write_text(json.dumps(data))
            self.assertEqual(len(verify_assets(record, commit)["assets"]), 8)
            with self.assertRaises(ValueError):
                verify_assets(record, "b" * 40)
            package(native, "c" * 40)
            with self.assertRaisesRegex(ValueError, "构建信息"):
                verify_assets(record, commit)
            for options, reason in (({"arch": "arm64"}, "构建信息"),
                                    ({"missing": True}, "缺少必要文件"),
                                    ({"corrupt": True}, "与清单不一致")):
                with self.subTest(options=options), self.assertRaisesRegex(ValueError, reason):
                    package(native, commit, **options)
                    verify_assets(record, commit)
            package(native, commit)
            edge.write_bytes(b"old edge")
            with self.assertRaisesRegex(ValueError, "校验文件"):
                verify_assets(record, commit)
            checksum(edge)
            with self.assertRaisesRegex(ValueError, "Edge"):
                verify_assets(record, commit)
            edge.write_bytes(b"edge")
            checksum(edge)
            platform.write_bytes(b"different platform")
            checksum(platform)
            with self.assertRaisesRegex(ValueError, "平台包"):
                verify_assets(record, commit)


if __name__ == "__main__":
    unittest.main()
