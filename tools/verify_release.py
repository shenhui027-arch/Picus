"""Run offline acceptance or read-only release preflight. Never change a tag or release asset."""

import argparse
import hashlib
import json
from pathlib import Path
import re
import subprocess
import sys
import tarfile
import zipfile

from release_evidence import check_cycle, coverage, distribution_changes, operation_catalog
from distribution import (ARCHES, MANIFEST, bundle_images, inventory, manifest_files, native_view,
                          package_check, reconcile, unique)

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT))
from deploy.native.package import digest, stream_digest


def run(*args):
    return subprocess.check_output(args, cwd=ROOT, encoding="utf-8", timeout=90).strip()


def check_unused(repo, tag):
    if not re.fullmatch(r"[\w-]+/[\w-][\w.-]*", repo):
        raise ValueError("需要明确指定 GitHub 仓库 owner/name")
    if run("git", "tag", "--list", tag):
        raise ValueError("本地已有标签 " + tag)
    path = "repos/" + repo
    # Release lists hide drafts from callers who lack push permission.
    if run("gh", "api", path, "--jq", ".permissions.push") != "true":
        raise ValueError("无法确认发版权限及草稿，请先核对仓库和登录身份")
    refs = run("gh", "api", path + "/git/matching-refs/tags/" + tag, "--jq", ".[].ref")
    if "refs/tags/" + tag in refs.splitlines():
        raise ValueError("远端已有标签 " + tag)
    releases = run("gh", "api", "--paginate", path + "/releases?per_page=100", "--jq", ".[].tag_name")
    if tag in releases.splitlines():
        raise ValueError("已有同版本发布或草稿 " + tag)


def verify_build(archive, commit, version, *, native_arch=None, expected=None):
    root = archive.name[:-len(".tar.gz")]
    wanted = {"BUILD_COMMIT": commit, "VERSION": version, "EDGE_VERSION": version}
    if native_arch:
        wanted["NATIVE"] = native_arch
    executable = "bin/picus-server" if native_arch else "images/picus-" + version + ".tar.gz"
    required = {"install.sh", "bin/picus", executable, "SHA256SUMS", *wanted}
    # Only new candidates require inventory. Do not rewrite previous original assets.
    if expected or native_arch:
        required.add(MANIFEST)
        prefix = "lib/edge/" if native_arch else "edge/"
        required.update(prefix + "picus-edge-linux-" + cpu for cpu in ARCHES)
    if expected:
        required.update(("images/LOCK", "images/verify.sh"))
        required.update(f"edge/picus-edge-{version}-linux-{cpu}.tar.gz" for cpu in ARCHES)
    declared, actual = {}, {}
    distribution = lock = None
    with tarfile.open(archive, "r|gz") as files:
        for member in files:
            if member.name == root and member.isdir():
                continue
            name = member.name[len(root) + 1:]
            if (not member.name.startswith(root + "/") or "\\" in name
                    or any(part in ("", ".", "..") for part in name.split("/"))):
                raise ValueError(archive.name + " 内存在异常路径")
            if member.isdir():
                continue
            if not member.isfile() or name in actual:
                raise ValueError(archive.name + " 内存在异常或重名文件")
            if expected or native_arch:
                if (name.startswith(("images/", "edge/", "lib/edge/")) and name not in required
                        and name not in (expected or {}) and name != ("lib/edge/EDGE_VERSION" if native_arch else "edge/SHA256SUMS")):
                    raise ValueError(archive.name + " 不应包含额外的镜像或 Edge 文件 " + name)
            if name in required and member.size == 0:
                raise ValueError(archive.name + " 内缺少有效的 " + name)
            source = files.extractfile(member)
            if name in ("SHA256SUMS", MANIFEST, "images/LOCK"):
                if member.size > 16 * 1024 * 1024:
                    raise ValueError(archive.name + " 内清单过大")
                data = source.read()
                if name == "SHA256SUMS":
                    declared = manifest_files(data)
                elif name == MANIFEST:
                    distribution = json.loads(data, object_pairs_hook=unique)
                else:
                    lock = data
                actual[name] = hashlib.sha256(data).hexdigest()
            elif name in wanted:
                data = source.read(257)
                if len(data) > 256 or data.decode().strip() != wanted[name]:
                    raise ValueError(archive.name + " 的构建信息不匹配")
                actual[name] = hashlib.sha256(data).hexdigest()
            else:
                actual[name] = stream_digest(source)
    if not required <= actual.keys():
        raise ValueError(archive.name + " 缺少必要文件 " + ", ".join(sorted(required - actual.keys())))
    if any(actual.get(name) != sha for name, sha in (expected or {}).items()):
        raise ValueError(archive.name + " 内置 Edge 或清单摘要不匹配")
    del actual["SHA256SUMS"]
    if actual != declared:
        raise ValueError(archive.name + " 内文件与清单不一致")
    if expected or native_arch:
        package_check(distribution, version, native_arch or root.rsplit("-", 1)[-1], actual, lock)
    return distribution


def checked_digest(file):
    sidecar = file.with_name(file.name + ".sha256")
    if any(p.is_symlink() or not p.is_file() or p.stat().st_size == 0 for p in (file, sidecar)):
        raise ValueError("缺少附件或校验文件 " + file.name)
    sha = digest(file)
    if sidecar.read_text(encoding="utf-8").split() != [sha, file.name]:
        raise ValueError("校验文件与附件不匹配 " + file.name)
    return sha


def verify_assets(record, commit):
    data = json.loads(record.read_text(encoding="utf-8"))
    version, arch = data["version"], data["arch"]
    if (not re.fullmatch(r"[0-9]+\.[0-9]+\.[0-9]+(?:-[a-zA-Z0-9.-]+)?", version)
            or arch not in ("amd64", "arm64") or not re.fullmatch(r"[0-9a-f]{40}", commit)
            or data["commit"] != commit):
        raise ValueError("版本、架构或构建提交与发布记录不一致")
    platform = f"picus-{version}-linux-{arch}"
    if record.is_symlink() or record.name != platform + ".release.json":
        raise ValueError("平台发布记录路径不匹配")
    dist = record.parent
    native = f"picus-{version}-native-linux-{arch}.tar.gz"
    edge = f"picus-edge-{version}-oci.tar"
    notices = f"picus-{version}-NOTICES.zip"
    assets = {}
    for name in (platform + ".tar.gz", native, edge, notices):
        file = dist / name
        sidecar = dist / (name + ".sha256")
        sha = checked_digest(file)
        if name == platform + ".tar.gz" and data["archive_digest"] != "sha256:" + sha:
            raise ValueError("平台包与发布记录不一致")
        if name == notices:
            with zipfile.ZipFile(file) as z:
                if not any(i.file_size for i in z.infolist() if not i.is_dir()) or z.testzip():
                    raise ValueError("第三方声明包无效")
        assets[name] = sha
        assets[sidecar.name] = digest(sidecar)
    manifest_digest = data["manifest_digest"]
    image_lock = data.get("image_lock_digest", "")
    if not all(re.fullmatch(r"sha256:[0-9a-f]{64}", value) for value in (manifest_digest, image_lock)):
        raise ValueError("缺少平台或镜像清单摘要")
    # Check the bytes that will be published, not a mutable unpacked directory.
    distribution = verify_build(dist / (platform + ".tar.gz"), commit, version, expected={
        "SHA256SUMS": manifest_digest[7:], "edge/" + edge: assets[edge], "images/LOCK": image_lock[7:],
    })
    installed = verify_build(dist / native, commit, version, native_arch=arch)
    if installed != native_view(distribution):
        raise ValueError("原生包分发清单与平台包不一致")
    images, bundle_sha = set(), None
    if data.get("bundle_digest"):
        bundle = dist / f"picus-{version}-images-{arch}.tar.gz"
        bundle_sha = checked_digest(bundle)
        if "sha256:" + bundle_sha != data["bundle_digest"]:
            raise ValueError("候选离线镜像包与发布记录不匹配")
        images = bundle_images(bundle, distribution, full=True)
    report = reconcile(distribution, dist / notices, images)
    if report["pending"]:
        raise ValueError("缺少有效的第三方声明或待确认：" + ", ".join(report["pending"]))
    report["native_external"] = installed["external"]
    report["bundle_sha256"] = bundle_sha
    return {"tag": "v" + version, "commit": commit, "assets": assets, "distribution": report}


def candidate_manifest(record):
    commit = run("git", "rev-parse", "HEAD")
    target = run("git", "show", commit + ":tools/release-version")
    if not re.fullmatch(r"(?:0|[1-9][0-9]*)(?:\.(?:0|[1-9][0-9]*)){2}", target):
        raise ValueError("源码提交中的目标版本无效")
    manifest = verify_assets(record, commit)
    if manifest["tag"] != "v" + target:
        raise ValueError("正式发布只接受当前源码的目标版本 " + target + "，不能使用预览包或其他版本的附件")
    return manifest


def release_source(tag, commit, arch):
    version = tag[1:]
    files = run("git", "ls-tree", "--name-only", commit + ":server/internal/store/migrations")
    ids = sorted(int(name.split("_")[0]) for name in files.splitlines() if name.endswith(".sql"))
    if not ids or len(set(ids)) != len(ids):
        raise ValueError(tag + " 迁移目录为空或有重复版本")
    return {"version": version, "commit": commit, "arch": arch, "platform": f"picus-{version}-linux-{arch}.tar.gz",
            "bundle": f"picus-{version}-images-{arch}.tar.gz", "migrations": ",".join(map(str, ids)),
            "probe": "healthz" if tuple(map(int, version.split("."))) < (0, 1, 7) else "readyz"}


def sources(record, manifest):
    data = json.loads(record.read_text(encoding="utf-8"))
    tags = run("git", "tag", "--list", "v*", "--sort=-version:refname")
    prior = next((t for t in tags.splitlines() if re.fullmatch(r"v\d+\.\d+\.\d+", t)), None)
    if not prior or tuple(map(int, prior[1:].split("."))) >= tuple(map(int, manifest["tag"][1:].split("."))):
        raise ValueError("缺少上一正式发布标签，或目标版本已经发布")
    previous = release_source(prior, run("git", "rev-parse", "refs/tags/" + prior + "^{commit}"), data["arch"])
    candidate = release_source(manifest["tag"], manifest["commit"], data["arch"])
    candidate["image_id"] = data["image_id"]
    candidate["image_lock_digest"] = data["image_lock_digest"]
    candidate["platform_sha256"] = manifest["assets"][candidate["platform"]]
    candidate["bundle_sha256"] = manifest["distribution"]["bundle_sha256"]
    if not candidate["bundle_sha256"] or data["bundle_digest"] != "sha256:" + candidate["bundle_sha256"]:
        raise ValueError("候选离线镜像包与发布记录不匹配，请用 release.sh --bundle")
    return previous, candidate


def support(previous, candidate, reason, reviewed, reports):
    def table(source):
        return run("git", "show", source["commit"] + ":docs/支持的组件.md")
    directory = "server/internal/skillops/ops/"
    catalog = operation_catalog(run("git", "grep", "-h", "-e", "^- id: ", candidate["commit"],
                                    "--", directory + "*.yaml")) if reports else {}
    scope = coverage(table(candidate), table(previous), "v" + previous["version"], candidate["commit"],
                     reason, reviewed, reports, catalog)
    changed = run("git", "diff", "--name-only", previous["commit"], candidate["commit"], "--", directory)
    affected = {Path(name).stem for name in changed.splitlines() if name.endswith(".yaml")}
    for key, item in scope["items"].items():
        if key in affected and item["source"] != "reviewed":
            raise ValueError(key + " 操作目录已变更，需完整实测并用 --reviewed 复核该组件")
    return scope


def acceptance_file(record):
    return record.with_name(record.name.removesuffix(".release.json") + ".acceptance.json")


def run_offline(record, args):
    manifest = candidate_manifest(record)
    output = acceptance_file(record)
    if output.exists() or output.is_symlink():
        raise ValueError("验收记录已存在，请另存上次记录后重新验收")
    if run("git", "status", "--porcelain", "--", "tools"):
        raise ValueError("正式包演练需要使用打包提交中的验收脚本")
    previous, candidate = sources(record, manifest)
    if any(p.parent.resolve() != record.parent.resolve() for p in args.integration):
        raise ValueError("请把真实依赖记录与发布记录放在同一目录")
    scope = support(previous, candidate, args.carry_reason, args.reviewed, args.integration)
    old = args.offline / previous["platform"]
    previous["platform_sha256"] = checked_digest(old)
    previous["bundle_sha256"] = checked_digest(args.offline / previous["bundle"])
    prior = verify_build(old, previous["commit"], previous["version"])
    before = inventory(prior, bundle_images(args.offline / previous["bundle"], prior, full=True)) if prior else None
    command = [args.bash, "tools/verify-install.sh", "--matrix", args.offline.resolve().as_posix(),
               record.parent.resolve().as_posix(), candidate["arch"],
               previous["version"], candidate["version"], previous["platform_sha256"], previous["bundle_sha256"],
               candidate["platform_sha256"], candidate["bundle_sha256"], previous["probe"]]
    transcript = subprocess.check_output(command, cwd=ROOT, encoding="utf-8")
    fields = ["stage", "version", "image", "state", "fixture", "delivery", "migrations", "image_lock_digest"]
    rows = []
    for line in transcript.splitlines():
        parts = line.split("\t")
        if len(parts) != len(fields):
            raise ValueError("断网演练输出格式不符")
        rows.append(dict(zip(fields, parts)))
    check_cycle(rows, previous, candidate)
    result = {"network": "none", "assets": manifest["assets"], "previous": previous,
              "candidate": candidate, "cycle": rows, "support": scope}
    report = manifest["distribution"]
    result["distribution"] = {**report, **distribution_changes(report["items"], before)}
    with output.open("x", encoding="utf-8") as f:
        json.dump(result, f, ensure_ascii=False, indent=2)
        f.write("\n")
    print("断网演练通过，发布前仍需核对上版远端来源及附件：" + str(output))


def verify_acceptance(record, manifest):
    path = acceptance_file(record)
    if path.is_symlink() or not path.is_file():
        raise ValueError("请先使用 verify-install.sh --release 验收最终原包")
    evidence = json.loads(path.read_text(encoding="utf-8"))
    previous, candidate = sources(record, manifest)
    for key in ("platform_sha256", "bundle_sha256"):
        previous[key] = evidence["previous"][key]
        if not re.fullmatch(r"[0-9a-f]{64}", previous[key]):
            raise ValueError("缺少上一版原包或镜像包摘要")
    if (evidence["network"] != "none" or evidence["assets"] != manifest["assets"]
            or {**evidence["distribution"], "added": None, "removed": None} != manifest["distribution"]
            or evidence["previous"] != previous or evidence["candidate"] != candidate):
        raise ValueError("断网验收记录与当前发行物或上一正式版本不一致")
    check_cycle(evidence["cycle"], previous, candidate)
    scope = evidence["support"]
    files = []
    for name in scope["records"]:
        if Path(name).name != name:
            raise ValueError("真实依赖记录必须与验收记录同目录")
        files.append(record.parent / name)
    if scope != support(previous, candidate, scope["carry_reason"], scope["reviewed"], files):
        raise ValueError("支持清单、实测记录或沿用声明与验收时不一致")
    return previous


def check_previous(repo, previous):
    # The offline runner can compare only the local stable tag and downloaded checksum.
    # Resolve the actual published asset separately, under the existing release preflight.
    base = "repos/" + repo
    tag = "v" + previous["version"]
    latest = json.loads(run("gh", "api", base + "/releases/latest", "--jq",
                            "{tag:.tag_name,assets:[.assets[]|{name,digest}]}"))
    matches = [item["digest"] for item in latest["assets"] if item["name"] == previous["platform"]]
    if (latest["tag"] != tag or matches != ["sha256:" + previous["platform_sha256"]]
            or run("gh", "api", base + "/commits/" + tag, "--jq", ".sha") != previous["commit"]):
        raise ValueError("上一正式发布的标签、提交或平台包摘要与断网演练不一致")


def verify_release(record, repo):
    manifest = candidate_manifest(record)
    previous = verify_acceptance(record, manifest)
    check_unused(repo, manifest["tag"])
    check_previous(repo, previous)
    return {"repository": repo, **manifest}


def main():
    parser = argparse.ArgumentParser(description="断网演练或只读核验正式发布的来源、附件和版本唯一性")
    parser.add_argument("record", type=Path, help="平台构建生成的 .release.json")
    mode = parser.add_mutually_exclusive_group(required=True)
    mode.add_argument("--repo", help="发布目标 owner/name")
    mode.add_argument("--offline", type=Path, help="上一正式原包与镜像包所在目录")
    parser.add_argument("--bash", help=argparse.SUPPRESS)
    parser.add_argument("--carry-reason", default="", help="未重测范围沿用上一正式版的理由")
    parser.add_argument("--integration", action="append", type=Path, default=[], help="本次真实依赖记录")
    parser.add_argument("--reviewed", action="append", default=[], help="已逐项人工核对本版变体的组件 ID")
    args = parser.parse_args()
    if args.offline:
        if not args.bash:
            parser.error("请使用 bash tools/verify-install.sh --release 启动断网演练")
        run_offline(args.record, args)
    else:
        if args.integration or args.reviewed or args.carry_reason or args.bash:
            parser.error("正式预检只读取已完成的验收记录")
        print(json.dumps(verify_release(args.record, args.repo), indent=2))


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError, KeyError, TypeError, tarfile.TarError, zipfile.BadZipFile,
            subprocess.SubprocessError) as exc:
        sys.exit("发布核验中止：" + str(exc))
