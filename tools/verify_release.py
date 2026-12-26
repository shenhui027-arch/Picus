"""Read-only release preflight. Never create, move or delete a tag or an asset."""

import argparse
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


def verify_build(archive, commit, version, expected=None):
    root = archive.name[:-len(".tar.gz")]
    wanted = {root + "/BUILD_COMMIT": commit, root + "/VERSION": version}
    contents = {root + "/" + name: sha for name, sha in (expected or {}).items()}
    seen = set()
    with tarfile.open(archive, "r|gz") as files:
        for member in files:
            if member.name in wanted:
                if (member.name in seen or not member.isfile() or member.size > 256 or
                        files.extractfile(member).read().decode().strip() != wanted[member.name]):
                    raise ValueError(archive.name + " 的构建信息不匹配")
                seen.add(member.name)
            elif member.name in contents:
                if (member.name in seen or not member.isfile() or
                        stream_digest(files.extractfile(member)) != contents[member.name]):
                    raise ValueError(archive.name + " 内置 Edge 或清单摘要不匹配")
                seen.add(member.name)
    if seen != wanted.keys() | contents.keys():
        raise ValueError(archive.name + " 缺少版本或提交信息")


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
    verify_build(dist / (platform + ".tar.gz"), commit, version, {
        "SHA256SUMS": manifest_digest[7:], "edge/" + edge: assets[edge],
    })
    verify_build(dist / native, commit, version)
    return {"tag": "v" + version, "commit": commit, "assets": assets}


def main():
    parser = argparse.ArgumentParser(description="只读核验正式发布的来源、附件和版本唯一性")
    parser.add_argument("record", type=Path, help="平台构建生成的 .release.json")
    parser.add_argument("--repo", required=True, help="发布目标 owner/name")
    args = parser.parse_args()
    manifest = verify_assets(args.record, run("git", "rev-parse", "HEAD"))
    check_unused(args.repo, manifest["tag"])
    print(json.dumps({"repository": args.repo, **manifest}, indent=2))


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError, KeyError, TypeError, tarfile.TarError, zipfile.BadZipFile,
            subprocess.SubprocessError) as exc:
        sys.exit("发布核验中止：" + str(exc))
