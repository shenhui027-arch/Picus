"""Inventory build outputs and reconcile them with separately reviewed notice files."""

import argparse
import hashlib
import json
from pathlib import Path
import re
import sys
import tarfile
import zipfile

from release_evidence import distribution_changes

MANIFEST = "distribution-manifest.json"
ARCHES = ("amd64", "arm64")
LINKED = {"MIT", "ISC", "BSD-2-Clause", "BSD-3-Clause", "Apache-2.0", "0BSD"}
ROOT = Path(__file__).resolve().parents[1]


def sha256(data):
    return hashlib.sha256(data).hexdigest()


def unique(pairs):
    result = {}
    for name, value in pairs:
        if name in result:
            raise ValueError("重复的清单项 " + name)
        result[name] = value
    return result


def manifest_files(data):
    entries = {}
    for line in data.decode().splitlines():
        sha, _, name = line.partition("  ")
        if not name or name in entries or not re.fullmatch(r"[0-9a-f]{64}", sha):
            raise ValueError("归档内清单格式无效或包含重名文件")
        entries[name] = sha
    return entries


def build_inputs(inputs, arch):
    groups, binaries, licenses = {}, {}, {}
    targets = [("platform", "picus", arch)] + [(f"edge-{a}", f"picus-edge-linux-{a}", a) for a in ARCHES]
    for target, name, cpu in targets:
        digest, *rows, platform = (inputs / name).read_text(encoding="utf-8").splitlines()
        if not re.fullmatch("[a-f0-9]{64}", digest) or platform != "GOARCH=" + cpu:
            raise ValueError(name + " 缺少二进制摘要或实际架构不符")
        modules = []
        for row in rows:
            module, version = row.split()
            modules.append(f"go:{module}@{version}")
        if len(modules) < 2 or not modules[0].startswith("go:go@go") or len(set(modules)) != len(modules):
            raise ValueError(name + " 缺少有效的 Go 构建信息")
        groups[target] = sorted(modules)
        binaries[name] = digest
    # Vite reports package versions present in emitted chunks, not the dev/optional lock graph.
    entries = json.loads((inputs / "web.json").read_bytes())
    for package in entries:
        key = "npm:" + package["name"] + "@" + package["version"]
        if not package["name"] or package["version"] in ("", "0.0.0") or key in licenses:
            raise ValueError("前端依赖版本缺失或重复 " + key)
        licenses[key] = package.get("identifier")
    if not licenses:
        raise ValueError("前端构建缺少分发依赖")
    groups["web"] = sorted(licenses)
    prices = ROOT / "server/internal/llm/catalog"
    as_of = json.loads((prices / "prices.json").read_bytes())["as_of"]
    key = "data:models.dev@" + as_of
    groups["data"] = [key]
    licenses[key] = (prices / "models.dev.LICENSE").read_text(encoding="utf-8").splitlines()[0].removesuffix(" License")
    return {"arch": arch, "groups": groups, "binaries": binaries, "licenses": licenses}


def locked_images(data, arch, version):
    images = {}
    for line in data.decode().splitlines():
        platform, scope, tag, config, source = line.split()
        if (platform != "linux/" + arch or scope not in ("core", "obs") or tag in images
                or not re.fullmatch(r"sha256:[a-f0-9]{64}", config)):
            raise ValueError("镜像清单存在重复、摘要或架构错误 " + tag)
        if tag == "picus/picus:" + version:
            if source != "package" or scope != "core":
                raise ValueError("平台镜像来源不符")
        else:
            repo = tag.rsplit(":", 1)[0]
            if "/" not in repo:
                repo = "library/" + repo
            if not re.fullmatch(re.escape("docker.io/" + repo) + r"@sha256:[a-f0-9]{64}", source):
                raise ValueError("镜像清单缺少匹配的固定来源 " + tag)
        images[tag] = {"scope": scope, "config": config, "source": source}
    if "picus/picus:" + version not in images or len(images) < 2:
        raise ValueError("镜像清单缺少平台或第三方镜像")
    return images


def native_view(manifest):
    return {**manifest, "groups": {k: v for k, v in manifest["groups"].items() if k not in ("platform-image", "edge-image")},
            "images": {}, "external": ["PostgreSQL / pgvector", "observability"]}


def collect(inputs, arch, package, edge_base):
    manifest = build_inputs(inputs, arch)
    if not package:
        print({target: len(items) for target, items in manifest["groups"].items()})
        return
    version = (package / "VERSION").read_text().strip()
    if not edge_base or not re.fullmatch(r"[^@]+@sha256:[a-f0-9]{64}", edge_base):
        raise ValueError("缺少已固定的运行时基础镜像")
    for target in ("platform-image", "edge-image"):
        manifest["groups"][target] = ["base:" + edge_base]
    manifest.update(version=version, external=["observability (deploy.observability.bundled=false)"],
                    images=locked_images((package / "images/LOCK").read_bytes(), arch, version))
    (package / MANIFEST).write_bytes((json.dumps(manifest, indent=2, sort_keys=True) + "\n").encode())


def package_check(manifest, version, arch, files, lock=None):
    native = lock is None
    groups = {"platform", "edge-amd64", "edge-arm64", "web", "data"}
    if not native:
        groups.update(("platform-image", "edge-image"))
    if (manifest["version"] != version or manifest["arch"] != arch or arch not in ARCHES
            or set(manifest["groups"]) != groups or not all(manifest["groups"].values())
            or set(manifest["licenses"]) != set(manifest["groups"]["web"] + manifest["groups"]["data"])
            or manifest["images"] != ({} if native else locked_images(lock, arch, version))):
        raise ValueError("分发清单的版本、架构、目标或镜像与发行物不符")
    for target, entries in manifest["groups"].items():
        prefix = {"web": "npm:", "data": "data:", "platform-image": "base:", "edge-image": "base:"}.get(target, "go:")
        if len(set(entries)) != len(entries) or any(not item.startswith(prefix) for item in entries):
            raise ValueError("分发清单包含错误或重复组件 " + target)
    for cpu in ARCHES:
        name = "picus-edge-linux-" + cpu
        path = ("lib/edge/" if native else "edge/") + name
        if files.get(path) != manifest["binaries"][name]:
            raise ValueError("分发清单与 Edge 二进制不符 " + name)
    if native and files.get("bin/picus-server") != manifest["binaries"]["picus"]:
        raise ValueError("分发清单与平台二进制不符")


def directory_inventory(root):
    # The quick comparison reads the package's signed-off input files. Formal
    # acceptance separately hashes every member of the original tarball.
    files = manifest_files((root / "SHA256SUMS").read_bytes())
    data = (root / MANIFEST).read_bytes()
    lock = None if "NATIVE" in files else (root / "images/LOCK").read_bytes()
    if sha256(data) != files.get(MANIFEST) or (lock is not None and sha256(lock) != files.get("images/LOCK")):
        raise ValueError("分发或镜像清单与 SHA256SUMS 不一致")
    manifest = json.loads(data, object_pairs_hook=unique)
    arch = (root / "NATIVE").read_text().strip() if lock is None else manifest["arch"]
    package_check(manifest, (root / "VERSION").read_text().strip(), arch, files, lock)
    return manifest


def bundle_images(path, manifest, *, full=False):
    # Read Docker save metadata only. Never unpack or execute anything from a bundle.
    images = manifest["images"]
    configs = {}
    for item in images.values():
        digest = item["config"].removeprefix("sha256:")
        configs[digest + ".json"] = configs["blobs/sha256/" + digest] = digest
    entries, verified = None, set()
    with tarfile.open(path, "r|*") as archive:
        for member in archive:
            if member.name == "manifest.json":
                if entries is not None or not member.isfile() or member.size > 8 * 1024 * 1024:
                    raise ValueError("离线镜像包 manifest.json 无效")
                entries = json.load(archive.extractfile(member), object_pairs_hook=unique)
            elif member.name in configs:
                if (member.name in verified or not member.isfile() or member.size > 16 * 1024 * 1024
                        or sha256(archive.extractfile(member).read()) != configs[member.name]):
                    raise ValueError("离线镜像配置摘要不匹配 " + member.name)
                verified.add(member.name)
    seen = set()
    for entry in entries or ():
        if not entry["RepoTags"]:
            raise ValueError("离线镜像缺少标签")
        for tag in entry["RepoTags"]:
            if tag in seen or tag not in images:
                raise ValueError("离线镜像包包含重复或未声明镜像 " + tag)
            config = images[tag]["config"].removeprefix("sha256:")
            if entry["Config"] not in verified or configs[entry["Config"]] != config:
                raise ValueError("离线镜像与锁定版本不符 " + tag)
            seen.add(tag)
    core = {tag for tag, item in images.items() if item["scope"] == "core"}
    if not seen or (seen != images.keys() and (full or seen != core)):
        raise ValueError("离线镜像包缺少锁定镜像")
    return seen


def inventory(manifest, images):
    scopes = {}
    for target, items in manifest["groups"].items():
        for item in items:
            scopes.setdefault(item, []).append(target)
    for tag in sorted(images):
        item = manifest["images"][tag]
        if item["source"] != "package":
            scopes["image:" + tag + "@" + item["config"]] = ["offline-" + item["scope"]]
    return scopes


def reconcile(manifest, notices, images, previous=None):
    """A component is covered only by a concrete, checksum-bound file in the notices ZIP."""
    scopes = inventory(manifest, images)
    pending, items = [], {}
    with zipfile.ZipFile(notices) as archive:
        names = set(archive.namelist())
        if len(names) != len(archive.infolist()) or "notices.json" not in names:
            raise ValueError("第三方声明包缺少 notices.json 或存在重名文件")
        declarations = json.loads(archive.read("notices.json"), object_pairs_hook=unique)
        if not isinstance(declarations, dict):
            raise ValueError("第三方声明索引必须由组件键映射到许可与文件")
        for key, targets in sorted(scopes.items()):
            entry = declarations.get(key)
            if not isinstance(entry, dict):
                entry = {}
            license_id = entry.get("license") or ""
            documents = entry.get("files") or {}
            if not isinstance(license_id, str) or not isinstance(documents, dict):
                license_id, documents = "", {}
            declared = manifest["licenses"].get(key)
            valid = bool(re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9.+-]*", license_id)
                         and license_id.upper() not in {"NONE", "UNKNOWN", "NOASSERTION", "PENDING", "TBD"}
                         and documents)
            if key.startswith(("go:", "npm:", "data:")):
                valid = valid and license_id in LINKED
            if declared:
                valid = valid and license_id in declared.strip("()").split(" OR ")
            for name, expected in documents.items():
                if (name not in names or name == "notices.json" or "\\" in name
                        or any(p in ("", ".", "..") for p in name.split("/"))):
                    valid = False
                    break
                content = archive.read(name)
                if not content.strip() or sha256(content) != expected:
                    valid = False
                    break
            if not valid:
                pending.append(key)
            items[key] = {"targets": sorted(targets), "license": license_id if valid else None}
    before = None
    if previous:
        included = {manifest["images"][tag]["scope"] for tag in images}
        before = inventory(previous, [tag for tag, item in previous["images"].items() if item["scope"] in included])
    return {"items": items, "pending": pending, "external": manifest["external"],
            **distribution_changes(items, before)}


def main():
    parser = argparse.ArgumentParser(description="生成分发清单或核对第三方声明及版本差异")
    modes = parser.add_subparsers(dest="mode", required=True)
    generate = modes.add_parser("collect")
    generate.add_argument("inputs", type=Path)
    generate.add_argument("arch", choices=ARCHES)
    generate.add_argument("package", type=Path, nargs="?")
    generate.add_argument("edge_base", nargs="?")
    check = modes.add_parser("check")
    check.add_argument("package", type=Path)
    check.add_argument("notices", type=Path)
    check.add_argument("--bundle", type=Path)
    check.add_argument("--previous", type=Path)
    args = parser.parse_args()
    if args.mode == "collect":
        collect(args.inputs, args.arch, args.package, args.edge_base)
        return
    manifest = directory_inventory(args.package)
    previous = None
    if args.previous:
        (args.previous / "VERSION").read_bytes()
        if (args.previous / MANIFEST).is_file():
            previous = directory_inventory(args.previous)
    images = bundle_images(args.bundle, manifest) if args.bundle else set()
    report = reconcile(manifest, args.notices, images, previous)
    print(json.dumps(report, indent=2, ensure_ascii=False))
    if report["pending"]:
        sys.exit("第三方声明缺项或待确认：" + ", ".join(report["pending"]))


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError, TypeError, KeyError, tarfile.TarError, zipfile.BadZipFile) as exc:
        sys.exit("分发清单核验中止：" + str(exc))
