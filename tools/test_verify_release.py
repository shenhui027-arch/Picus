"""Only offline fixtures. No GitHub writes, credentials or real release files."""

import hashlib
import io
import json
from pathlib import Path
import subprocess
import tarfile
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import patch
import zipfile

from distribution import (ARCHES, MANIFEST, bundle_images, collect, directory_inventory, inventory,
                          native_view, reconcile, sha256)
from release_evidence import coverage, operation_catalog, operation_rows
from verify_release import (acceptance_file, check_previous, check_unused, digest, run_offline, support,
                            verify_acceptance, verify_assets, verify_build, verify_release)


def fixture_inventory(root):
    (root / "images").mkdir()
    (root / "VERSION").write_text("1.2.3")
    (root / "picus").write_text(sha256(b"server") + "\ngo go1.27\nlib v2\nGOARCH=amd64\n")
    for cpu in ARCHES:
        (root / ("picus-edge-linux-" + cpu)).write_text(
            sha256(cpu.encode()) + "\ngo go1.27\nedge v1\nGOARCH=" + cpu + "\n")
    (root / "web.json").write_text(json.dumps([{"name": "@scope/ui", "version": "1.0", "identifier": "MIT"}]))
    rows = []
    for scope, tag in (("core", "picus/picus:1.2.3"), ("core", "db:1"), ("obs", "metrics:2")):
        config = "sha256:" + sha256(tag.encode())
        source = "package" if tag.startswith("picus/") else "docker.io/library/" + tag.split(":")[0] + "@" + config
        rows.append(f"linux/amd64 {scope} {tag} {config} {source}\n")
    (root / "images/LOCK").write_bytes("".join(rows).encode())
    collect(root, "amd64", root, "alpine:3.21@sha256:" + "b" * 64)
    return json.loads((root / MANIFEST).read_bytes())


def fixture_notices(path, keys, *, missing=None, unknown=None, corrupt=None):
    declarations = {}
    with zipfile.ZipFile(path, "w") as archive:
        for i, key in enumerate(sorted(keys)):
            if key == missing:
                continue
            name = f"licenses/{i}.txt"
            data = ("license fixture " + key).encode()
            archive.writestr(name, data)
            declarations[key] = {"license": "UNKNOWN" if key == unknown else "MIT",
                                 "files": {name: "a" * 64 if key == corrupt else sha256(data)}}
        archive.writestr("notices.json", json.dumps(declarations))


def fixture_bundle(path, tags, *, corrupt=None):
    with tarfile.open(path, "w:gz") as archive:
        def write(name, data):
            info = tarfile.TarInfo(name)
            info.size = len(data)
            archive.addfile(info, io.BytesIO(data))

        entries = []
        for tag in tags:
            config = "blobs/sha256/" + sha256(tag.encode())
            entries.append({"Config": config, "RepoTags": [tag]})
            write(config, b"changed" if tag == corrupt else tag.encode())
        write("manifest.json", json.dumps(entries).encode())


class ReleaseCheck(unittest.TestCase):
    def test_actual_scopes_diff_and_unresolved_notices(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            current = fixture_inventory(root)
            previous = json.loads(json.dumps(current))
            previous["groups"]["web"] = ["npm:former@1"]
            notices = root / "NOTICES.zip"
            bundle = root / "images.tar.gz"
            fixture_bundle(bundle, current["images"])
            images = bundle_images(bundle, current, full=True)
            all_keys = inventory(current, images)
            fixture_notices(notices, all_keys)
            report = reconcile(current, notices, images, previous)
            self.assertEqual(report["added"], ["npm:@scope/ui@1.0"])
            self.assertEqual(report["removed"], ["npm:former@1"])
            self.assertEqual(report["pending"], [])
            self.assertEqual(report["items"]["go:edge@v1"]["targets"], ["edge-amd64", "edge-arm64"])
            self.assertEqual(report["items"]["go:lib@v2"]["targets"], ["platform"])
            self.assertNotIn("observability", report["items"])
            offline = next(k for k in all_keys if k.startswith("image:metrics:"))
            fixture_notices(notices, all_keys, missing=offline, unknown="go:lib@v2", corrupt="go:edge@v1")
            self.assertEqual(set(reconcile(current, notices, images)["pending"]),
                             {offline, "go:lib@v2", "go:edge@v1"})
            fixture_bundle(bundle, ["picus/picus:1.2.3", "db:1"])
            core = bundle_images(bundle, current)
            self.assertNotIn(offline, inventory(current, core))
            self.assertEqual(reconcile(current, notices, core, current)["removed"], [])
            with self.assertRaisesRegex(ValueError, "缺少锁定镜像"):
                bundle_images(bundle, current, full=True)
            fixture_bundle(bundle, current["images"], corrupt="db:1")
            with self.assertRaisesRegex(ValueError, "配置摘要"):
                bundle_images(bundle, current)
            fixture_bundle(bundle, [*current["images"], "extra:1"])
            with self.assertRaisesRegex(ValueError, "未声明镜像"):
                bundle_images(bundle, current)

    def test_unpacked_comparison_rejects_an_inventory_changed_after_packaging(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            current = fixture_inventory(root)
            files = {path: digest(root / path) for path in ("images/LOCK", MANIFEST, "VERSION")}
            files.update({"edge/" + name: sha for name, sha in current["binaries"].items() if name != "picus"})
            (root / "SHA256SUMS").write_text("".join(f"{sha}  {name}\n" for name, sha in files.items()))
            self.assertEqual(directory_inventory(root), current)
            current["groups"]["edge-arm64"] = []
            (root / MANIFEST).write_text(json.dumps(current))
            with self.assertRaisesRegex(ValueError, "SHA256SUMS"):
                directory_inventory(root)

    def test_only_the_pinned_stable_version_may_reach_github(self):
        commit = "b" * 40
        for tag in ("v1.2.3", "v1.2.3-rc.1", "v1.2.4-0.local.9", "v1.2.4"):
            with self.subTest(tag=tag), patch("verify_release.run", side_effect=[commit, "1.2.3"]) as git, \
                    patch("verify_release.verify_assets", return_value={"tag": tag}) as assets, \
                    patch("verify_release.verify_acceptance") as acceptance, \
                    patch("verify_release.check_previous") as previous, \
                    patch("verify_release.check_unused") as remote:
                if tag == "v1.2.3":
                    self.assertEqual(verify_release("record", "org/project")["tag"], tag)
                    remote.assert_called_once_with("org/project", tag)
                    previous.assert_called_once_with("org/project", acceptance.return_value)
                else:
                    with self.assertRaisesRegex(ValueError, "目标版本"):
                        verify_release("record", "org/project")
                    acceptance.assert_not_called()
                    remote.assert_not_called()
                git.assert_called_with("git", "show", commit + ":tools/release-version")
                assets.assert_called_once_with("record", commit)

    def test_offline_cycle_binds_both_originals_and_rejects_incomplete_or_stale_evidence(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            record = root / "picus-0.1.7-linux-amd64.release.json"
            output = acceptance_file(record)
            args = SimpleNamespace(offline=root, bash="bash", integration=[], reviewed=[], carry_reason="未改组件")

            def asset(name):
                path = root / name
                path.write_bytes(name.encode())
                (root / (name + ".sha256")).write_text(digest(path) + "  " + name)
                return digest(path)

            old = asset("picus-0.1.6-linux-amd64.tar.gz")
            asset("picus-0.1.6-images-amd64.tar.gz")
            bundle = asset("picus-0.1.7-images-amd64.tar.gz")
            record.write_text(json.dumps({"arch": "amd64", "bundle_digest": "sha256:" + bundle,
                                          "image_lock_digest": "sha256:" + "d" * 64,
                                          "image_id": "sha256:" + "2" * 64}))
            manifest = {"tag": "v0.1.7", "commit": "b" * 40, "assets": {"picus-0.1.7-linux-amd64.tar.gz": "c" * 64},
                        "distribution": {"items": {}, "bundle_sha256": bundle, "added": None, "removed": None}}

            def git(_, cmd, *params):
                if cmd == "ls-tree":
                    return "00001_base.sql" + ("\n20261228110400_notify.sql" if params[-1].startswith("b") else "")
                return {"status": "", "diff": "", "tag": "v0.1.7-rc.2\nv0.1.6", "rev-parse": "a" * 40,
                        "show": "| Redis | 1 | 6 | read |\n| **合计** | **1** | | |"}[cmd]

            def stage(name, marker, prior=False):
                return "\t".join((name, "0.1.6" if prior else "0.1.7", "sha256:" + ("1" if prior else "2") * 64,
                                  "legacy" if prior else "ready", "release-" + marker + "|fixture|2026-01-02 03:04:05",
                                  "" if name == "fresh" else "release-" + marker + "|failed|f|" + ("legacy" if prior else "-1"),
                                  "1" if prior else "1,20261228110400", "-" if prior else "sha256:" + "d" * 64))

            transcript = "\n".join((stage("fresh", "clean"), stage("previous", "before", True),
                                    stage("upgrade", "before"), stage("changed", "changed"),
                                    stage("rollback", "before", True), stage("reupgrade", "before")))
            with patch("verify_release.run", side_effect=git), \
                    patch("verify_release.candidate_manifest", return_value=manifest), \
                    patch("verify_release.verify_build", return_value=None) as build, \
                    patch("verify_release.subprocess.check_output") as dind, \
                    patch("builtins.print"), \
                    patch("verify_release.check_unused") as remote:
                with self.assertRaisesRegex(ValueError, "最终原包"):
                    verify_release(record, "org/project")
                remote.assert_not_called()
                for bad in (transcript.rsplit("\n", 1)[0], transcript.replace("ready", "legacy"),
                            transcript.replace("ready", "degraded"),
                            transcript.replace("2" * 64, "3" * 64),
                            transcript.replace("d" * 64, "e" * 64),
                            transcript.replace("release-changed", "release-before"),
                            transcript.replace(stage("rollback", "before", True), stage("rollback", "changed", True)),
                            transcript.replace("1,20261228110400", "1"),
                            transcript.replace("|failed|f|-1", "|failed|f|0"),
                            transcript.replace("|failed|f|legacy", "|failed|f|-1")):
                    dind.return_value = bad
                    with self.assertRaises(ValueError):
                        run_offline(record, args)
                    self.assertFalse(output.exists())
                dind.return_value = transcript
                run_offline(record, args)
                build.assert_called_with(root / "picus-0.1.6-linux-amd64.tar.gz", "a" * 40, "0.1.6")
                self.assertIn(old, dind.call_args.args[0])
                self.assertIn(bundle, dind.call_args.args[0])
                self.assertEqual(verify_acceptance(record, manifest)["platform_sha256"], old)
                with self.assertRaisesRegex(ValueError, "不一致"):
                    verify_acceptance(record, {**manifest, "assets": {**manifest["assets"], "another": "x"}})
                report = json.loads(output.read_text(encoding="utf-8"))
                report["cycle"][2]["state"] = "not_ready"
                output.write_text(json.dumps(report))
                with self.assertRaisesRegex(ValueError, "升级|upgrade"):
                    verify_release(record, "org/project")
                remote.assert_not_called()

    def test_published_predecessor_must_match_asset_and_tag_commit(self):
        previous = {"version": "0.1.6", "platform": "platform", "platform_sha256": "a" * 64, "commit": "b" * 40}
        latest = {"tag": "v0.1.6", "assets": [{"name": "platform", "digest": "sha256:" + "a" * 64}]}
        with patch("verify_release.run", side_effect=[json.dumps(latest), previous["commit"]]):
            check_previous("org/project", previous)
        for remote, commit in (({**latest, "tag": "v0.1.5"}, previous["commit"]),
                               ({**latest, "assets": []}, previous["commit"]), (latest, "c" * 40)):
            with patch("verify_release.run", side_effect=[json.dumps(remote), commit]), self.assertRaises(ValueError):
                check_previous("org/project", previous)

    def test_partial_real_records_cannot_promote_missing_or_skipped_support(self):
        table = "| Redis / Valkey | 2 | 6, 7 | read |\n| **合计** | **2** | | |"
        catalog = operation_catalog("- id: redis.info\n- id: redis.stats\n- id: other.info\n")
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "skill-clients-core.123"
            stamp = "<!-- picus-it " + "a" * 40 + " core -->"

            def report(status):
                path.write_text("header\n---\n| redis | 6 | redis.info | all | 通过 | |\n"
                                "| redis | 7 | redis.stats | all | " + status + " | |\n" + stamp, encoding="utf-8")

            def read(reviewed, prior=table, commit="a" * 40):
                return coverage(table, prior, "v0.1.6", commit, "未改范围沿用", reviewed, [path], catalog)["items"]["redis"]

            report("待实测")
            self.assertEqual(read([])["source"], "v0.1.6")
            self.assertEqual(read([])["passed_operations"], ["info"])
            self.assertEqual(read([])["skips"], ["待实测"])
            with self.assertRaises(ValueError):
                read(["redis"])
            with self.assertRaises(ValueError):
                read([], prior=table.replace("6, 7", "6"))
            with self.assertRaises(ValueError):
                read([], commit="b" * 40)
            report("通过")
            self.assertEqual(read(["redis"])["source"], "reviewed")

    def test_gate_and_review_count_only_catalog_operations_in_mixed_fixture_reports(self):
        table = "| Redis / Valkey | 2 | 6, 7 | read |\n| **合计** | **2** | | |"
        catalog = operation_catalog("- id: redis.info\n- id: redis.stats\n- id: other.info\n")
        notes = ["header", "---",
                 "| redis | 9 | Pending PR1/PR8/NR6 native version, ROLE | - | 通过 | 待实测条目 |",
                 "| redis | 9 | Pending PR8 ROLE | - | primary | 独立主节点 |",
                 "| redis | 9 | Pending NR2 Valkey keysizes | - | true | 段是否存在 |",
                 "| redis | 9 | other.info | - | 通过 | |", "| redis | 9 | obsolete | - | 通过 | |"]
        with self.assertRaisesRegex(ValueError, "目录操作"):
            operation_rows(notes, {"redis"}, catalog)
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "skill-clients-core.123"
            commit = "a" * 40

            def result(rows, reviewed):
                path.write_text("\n".join(rows + [f"<!-- picus-it {commit} core -->"]), encoding="utf-8")
                return coverage(table, table, "v0.1.6", commit, "沿用未测版本", reviewed, [path], catalog)["items"]["redis"]

            with self.assertRaisesRegex(ValueError, "目录操作"):
                result(notes, [])
            real = notes + ["| redis | 6 | redis.info | all | 通过 | |",
                            "| redis | 7 | stats/primary | all | 通过 | |",
                            "| redis | 7 | info | all | 通过 | |"]
            self.assertEqual(result(real, [])["source"], "v0.1.6")
            reviewed = result(real, ["redis"])
            self.assertEqual(reviewed["source"], "reviewed")
            self.assertEqual(reviewed["passed_operations"], ["info", "stats"])
            self.assertEqual(reviewed["observed_versions"], ["6", "7"])
            self.assertEqual(reviewed["skips"], [])
            with self.assertRaisesRegex(ValueError, "不足"):
                result(notes + real[-1:], ["redis"])

    def test_changed_catalog_requires_the_affected_component_only(self):
        previous = {"version": "0.1.6", "commit": "a" * 40}
        candidate = {"commit": "b" * 40}
        table = "| Redis | 2 | 7 | read |\n| nginx | 1 | 1.28 | read |\n| **合计** | **3** | | |"
        directory = "server/internal/skillops/ops/"

        def git(_, cmd, *params):
            return {"grep": "- id: redis.info\n- id: redis.cluster_health\n- id: nginx.status",
                    "show": table, "diff": directory + "redis.yaml"}[cmd]

        with tempfile.TemporaryDirectory() as directory_name, patch("verify_release.run", side_effect=git):
            path = Path(directory_name) / "skill-clients-core.456"
            stamp = "<!-- picus-it " + candidate["commit"] + " core -->"
            first = "header\n---\n| redis | 7 | redis.info | all | 通过 | |\n"
            path.write_text(first + stamp, encoding="utf-8")
            for reviewed in ([], ["redis"]):
                with self.assertRaises(ValueError):
                    support(previous, candidate, "nginx 未变更", reviewed, [path])
            path.write_text(first + "| redis | 7 | redis.cluster_health | cluster | 通过 | |\n" + stamp, encoding="utf-8")
            items = support(previous, candidate, "nginx 未变更", ["redis"], [path])["items"]
            self.assertEqual(items["redis"]["source"], "reviewed")
            self.assertEqual(items["nginx"]["source"], "v0.1.6")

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
            distribution = fixture_inventory(root)
            lock = (root / "images/LOCK").read_text()

            def checksum(p):
                (root / (p.name + ".sha256")).write_text(digest(p) + "  " + p.name + "\n")

            def package(p, revision, *, arch="amd64", missing=False, corrupt=False, legacy=False):
                files = {"VERSION": "1.2.3", "EDGE_VERSION": "1.2.3", "BUILD_COMMIT": revision,
                         "install.sh": "installer", "bin/picus": "cli"}
                if p == platform:
                    files.update({"images/picus-1.2.3.tar.gz": "image", "edge/" + edge.name: "edge",
                                  "images/LOCK": lock, "images/verify.sh": "check inputs"})
                    for cpu in ARCHES:
                        files[f"edge/picus-edge-1.2.3-linux-{cpu}.tar.gz"] = "image"
                else:
                    files["NATIVE"] = arch
                    if not missing:
                        files["bin/picus-server"] = "server"
                if not legacy:
                    files[MANIFEST] = json.dumps(distribution if p == platform else native_view(distribution))
                    for cpu in ARCHES:
                        files[("edge/" if p == platform else "lib/edge/") + "picus-edge-linux-" + cpu] = cpu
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

            package(platform, commit, legacy=True)
            self.assertIsNone(verify_build(platform, commit, "1.2.3"))
            with self.assertRaisesRegex(ValueError, MANIFEST):
                verify_build(platform, commit, "1.2.3", expected={"images/LOCK": sha256(lock.encode()),
                                                                 "edge/" + edge.name: sha256(b"edge")})
            sums = package(platform, commit)
            package(native, commit)
            edge.write_bytes(b"edge")
            checksum(edge)
            fixture_notices(notices, inventory(distribution, ()))
            checksum(notices)
            data = {"version": "1.2.3", "arch": "amd64", "commit": commit,
                    "archive_digest": "sha256:" + digest(platform),
                    "image_lock_digest": "sha256:" + sha256(lock.encode()),
                    "manifest_digest": "sha256:" + hashlib.sha256(sums.encode()).hexdigest()}
            record.write_text(json.dumps({**data, "manifest_digest": "sha256:" + "c" * 64}))
            with self.assertRaisesRegex(ValueError, "清单"):
                verify_assets(record, commit)
            record.write_text(json.dumps({**data, "image_lock_digest": "sha256:" + "c" * 64}))
            with self.assertRaisesRegex(ValueError, "清单"):
                verify_assets(record, commit)
            record.write_text(json.dumps(data))
            self.assertEqual(len(verify_assets(record, commit)["assets"]), 8)
            for missing in ("go:edge@v1", "npm:@scope/ui@1.0", "go:lib@v2"):
                fixture_notices(notices, inventory(distribution, ()), missing=missing)
                checksum(notices)
                with self.assertRaisesRegex(ValueError, missing):
                    verify_assets(record, commit)
            bundle = root / "picus-1.2.3-images-amd64.tar.gz"
            fixture_bundle(bundle, distribution["images"])
            checksum(bundle)
            record.write_text(json.dumps({**data, "bundle_digest": "sha256:" + digest(bundle)}))
            fixture_notices(notices, inventory(distribution, ()))
            checksum(notices)
            with self.assertRaisesRegex(ValueError, "image:db:1"):
                verify_assets(record, commit)
            fixture_notices(notices, inventory(distribution, distribution["images"]))
            checksum(notices)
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
