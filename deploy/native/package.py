"""Build the native tarball from a verified, unpacked Picus platform release."""

import hashlib
import json
import os
from pathlib import Path, PurePosixPath
import re
import shutil
import sys
import tarfile
import tempfile

sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "tools"))
from distribution import MANIFEST, native_view, package_check, unique


def digest(file):
    with file.open("rb") as f:
        return stream_digest(f)


def stream_digest(stream):
    sha = hashlib.sha256()
    for chunk in iter(lambda: stream.read(1024 * 1024), b""):
        sha.update(chunk)
    return sha.hexdigest()


def copy_image(image, dest, version, arch):
    # docker save includes manifest.json even with the OCI image store. Use
    # its ordered filesystem layers, not the first descriptor in index.json
    # (could be a nested index or a provenance manifest).
    with tarfile.open(image) as outer:
        entries = json.load(outer.extractfile("manifest.json"))
        if len(entries) != 1 or "picus/picus:" + version not in entries[0]["RepoTags"]:
            raise ValueError("平台镜像或版本不匹配")
        entry = entries[0]
        meta = json.load(outer.extractfile(entry["Config"]))
        if (meta["os"], meta["architecture"]) != ("linux", arch):
            raise ValueError("平台镜像架构不匹配")
        for layer in entry["Layers"]:
            with tarfile.open(fileobj=outer.extractfile(layer), mode="r|*") as files:
                for f in files:
                    name = PurePosixPath(f.name)
                    if f.isdir() or name.name == ".wh..wh..opq":
                        continue
                    if name == PurePosixPath("usr/local/bin/picus"):
                        out = dest / "bin" / "picus-server"
                    elif (len(name.parts) > 5 and name.parts[:4] == ("usr", "local", "share", "picus")
                          and name.parts[4] in {"edge", "skills"}):
                        out = dest / "lib" / Path(*name.parts[4:])
                    else:
                        continue
                    if not f.isfile() or ".." in name.parts or "\\" in f.name or ":" in f.name or name.name.startswith(".wh."):
                        raise ValueError("不支持的镜像条目：" + f.name)
                    out.parent.mkdir(exist_ok=True, parents=True)
                    with out.open("xb") as dst:
                        shutil.copyfileobj(files.extractfile(f), dst)
                    out.chmod(0o755 if f.mode & 0o111 else 0o644)
    for name in ("bin/picus-server", "lib/edge/picus-edge-linux-amd64", "lib/edge/picus-edge-linux-arm64"):
        with (dest / name).open("rb") as f:
            if f.read(4) != b"\x7fELF":
                raise ValueError("缺少 Linux 可执行文件：" + name)
    if (not any((dest / "lib/skills").glob("*/SKILL.md")) or
            (dest / "lib/edge/EDGE_VERSION").read_bytes() != (dest / "EDGE_VERSION").read_bytes()):
        raise ValueError("缺少内置技能或 Edge 版本不一致")


def build(src):
    match = re.fullmatch(r"picus-([0-9]+\.[0-9]+\.[0-9]+(?:-[a-zA-Z0-9.-]+)?)-linux-(amd64|arm64)", src.name)
    if not match:
        raise ValueError("需要标准平台发行目录 picus-<版本>-linux-<架构>")
    version, arch = match.groups()
    name = "picus-{}-native-linux-{}".format(version, arch)
    output = src.parent / (name + ".tar.gz")
    checksum = src.parent / (output.name + ".sha256")
    if output.exists() or checksum.exists():
        raise FileExistsError("目标发行包已存在：" + str(output))
    checks = {}
    for line in (src / "SHA256SUMS").read_text().splitlines():
        sha, path = line.split(None, 1)
        checks[PurePosixPath(path).as_posix()] = sha

    def verified(path):
        file = src / path
        if file.is_symlink() or file.resolve() != file or digest(file) != checks[path]:
            raise ValueError("平台文件校验失败：" + path)
        return file

    if verified("VERSION").read_text().strip() != version or "bin/picus" not in checks:
        raise ValueError("需使用包含 bin/picus 的同版本平台包，不能转换旧版安装目录")
    with tempfile.TemporaryDirectory(dir=src.parent) as tmp:
        root = Path(tmp) / name
        root.mkdir()
        for path in checks:
            if path not in {"VERSION", "EDGE_VERSION", "BUILD_COMMIT", "LICENSE"} and not path.startswith(("bin/", "catalog.d/")):
                continue
            if ".." in PurePosixPath(path).parts or "\\" in path or ":" in path:
                raise ValueError(path)
            target = root / ("conf" if path.startswith("catalog.d/") else "") / path
            target.parent.mkdir(parents=True, exist_ok=True)
            shutil.copyfile(verified(path), target)
        if not (root / "bin/picus").is_file() or not (root / "conf/catalog.d").is_dir() or not (root / "BUILD_COMMIT").is_file():
            raise ValueError("缺少管理入口或现场规则目录")
        copy_image(verified("images/picus-" + version + ".tar.gz"), root, version, arch)
        if MANIFEST not in checks:
            raise ValueError("平台包缺少分发清单，旧版仅支持原包只读核验")
        manifest = native_view(json.loads(verified(MANIFEST).read_bytes(), object_pairs_hook=unique))
        package_check(manifest, version, arch, {
            path: digest(root / path) for path in ("bin/picus-server", "lib/edge/picus-edge-linux-amd64",
                                                   "lib/edge/picus-edge-linux-arm64")
        })
        (root / MANIFEST).write_bytes((json.dumps(manifest, indent=2, sort_keys=True) + "\n").encode())
        for path in ["install.sh", "conf/application.example.yaml", "lib/picus.service"]:
            shutil.copyfile(Path(__file__).parent / Path(path).name, root / path)
        (root / "NATIVE").write_bytes((arch + "\n").encode())
        with (root / "SHA256SUMS").open("wb") as sums:
            for f in sorted(root.rglob("*")):
                if f.is_file() and f != root / "SHA256SUMS":
                    sums.write(("{}  {}\n".format(digest(f), f.relative_to(root).as_posix())).encode())

        def permissions(f):
            f.uid = f.gid = 0
            f.uname = f.gname = "root"
            f.mode = 0o755 if f.isdir() or f.name.startswith(name + "/bin/") or f.name.endswith("/install.sh") or (
                f.name.startswith(name + "/lib/edge/picus-edge-linux-")) else 0o644
            return f

        archive = Path(tmp) / output.name
        with tarfile.open(archive, "w:gz", compresslevel=4) as files:
            files.add(root, arcname=name, filter=permissions)
        sha = digest(archive)
        os.link(archive, output)
        with checksum.open("xb") as f:
            f.write(("{}  {}\n".format(sha, output.name)).encode())
        print(sha, output)


if __name__ == "__main__":
    build(Path(sys.argv[1]).resolve())
