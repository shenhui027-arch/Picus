"""Read-only release preflight. Never create, move or delete a tag or an asset."""

import argparse
import hashlib
import json
from pathlib import Path
import re
import subprocess
import sys
import tarfile
import zipfile

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT))
from deploy.native.package import digest, stream_digest


def run(*args):
    return subprocess.check_output(args, cwd=ROOT, text=True, timeout=90).strip()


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


def manifest_files(data):
    entries = {}
    for line in data.decode().splitlines():
        sha, _, name = line.partition("  ")
        if not name or name in entries or not re.fullmatch(r"[0-9a-f]{64}", sha):
            raise ValueError("归档内清单格式无效或包含重名文件")
        entries[name] = sha
    return entries


def verify_build(archive, commit, version, *, native_arch=None, expected=None):
    root = archive.name[:-len(".tar.gz")]
    wanted = {"BUILD_COMMIT": commit, "VERSION": version, "EDGE_VERSION": version}
    if native_arch:
        wanted["NATIVE"] = native_arch
    executable = "bin/picus-server" if native_arch else "images/picus-" + version + ".tar.gz"
    required = {"install.sh", "bin/picus", executable, "SHA256SUMS", *wanted}
    declared, actual = {}, {}
    with tarfile.open(archive, "r|gz") as files:
        for member in files:
            if member.isdir():
                continue
            name = member.name[len(root) + 1:]
            if (not member.isfile() or not member.name.startswith(root + "/") or name in actual
                    or any(part in ("", ".", "..") for part in name.split("/"))):
                raise ValueError(archive.name + " 内存在异常或重名文件")
            if name in required and member.size == 0:
                raise ValueError(archive.name + " 内缺少有效的 " + name)
            source = files.extractfile(member)
            if name == "SHA256SUMS":
                if member.size > 16 * 1024 * 1024:
                    raise ValueError(archive.name + " 内清单过大")
                data = source.read()
                declared = manifest_files(data)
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
        if any(p.is_symlink() or not p.is_file() or p.stat().st_size == 0 for p in (file, sidecar)):
            raise ValueError("缺少附件或校验文件 " + name)
        sha = digest(file)
        if sidecar.read_text(encoding="utf-8").split() != [sha, name]:
            raise ValueError("校验文件与附件不匹配 " + name)
        if name == platform + ".tar.gz" and data["archive_digest"] != "sha256:" + sha:
            raise ValueError("平台包与发布记录不一致")
        if name == notices:
            with zipfile.ZipFile(file) as z:
                if not any(i.file_size for i in z.infolist() if not i.is_dir()) or z.testzip():
                    raise ValueError("第三方声明包无效")
        assets[name] = sha
        assets[sidecar.name] = digest(sidecar)
    manifest_digest = data["manifest_digest"]
    if not re.fullmatch(r"sha256:[0-9a-f]{64}", manifest_digest):
        raise ValueError("缺少平台清单摘要")
    # Check the bytes that will be published, not a mutable unpacked directory.
    verify_build(dist / (platform + ".tar.gz"), commit, version, expected={
        "SHA256SUMS": manifest_digest[7:], "edge/" + edge: assets[edge],
    })
    verify_build(dist / native, commit, version, native_arch=arch)
    return {"tag": "v" + version, "commit": commit, "assets": assets}


def verify_release(record, repo):
    commit = run("git", "rev-parse", "HEAD")
    target = run("git", "show", commit + ":tools/release-version")
    if not re.fullmatch(r"(?:0|[1-9][0-9]*)(?:\.(?:0|[1-9][0-9]*)){2}", target):
        raise ValueError("源码提交中的目标版本无效")
    manifest = verify_assets(record, commit)
    if manifest["tag"] != "v" + target:
        raise ValueError("正式发布只接受当前源码的目标版本 " + target + "，不能使用预览包或其他版本的附件")
    check_unused(repo, manifest["tag"])
    return {"repository": repo, **manifest}


def main():
    parser = argparse.ArgumentParser(description="只读核验正式发布的来源、附件和版本唯一性")
    parser.add_argument("record", type=Path, help="平台构建生成的 .release.json")
    parser.add_argument("--repo", required=True, help="发布目标 owner/name")
    args = parser.parse_args()
    print(json.dumps(verify_release(args.record, args.repo), indent=2))


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError, KeyError, TypeError, tarfile.TarError, zipfile.BadZipFile,
            subprocess.SubprocessError) as exc:
        sys.exit("发布核验中止：" + str(exc))
