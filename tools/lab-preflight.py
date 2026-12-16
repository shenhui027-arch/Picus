"""在 Windows 上只读检查本机 Docker Desktop 演练资源，不启动已停止的 WSL 发行版。"""

import argparse
import json
import math
import re
import subprocess
import sys


def read(*command, encoding="utf-8"):
    result = subprocess.run(command, capture_output=True, timeout=8, check=True)
    return result.stdout.decode(encoding).strip()


def used_mib(value):
    used, separator, limit = value.partition("/")
    amount = re.fullmatch(r"([0-9]+(?:\.[0-9]+)?)\s*(B|KiB|MiB|GiB|TiB|kB|MB|GB)", used.strip())
    if not amount or not separator or not limit.strip():
        return None
    number, unit = amount.groups()
    bytes_per_unit = {
        "B": 1, "KiB": 1024, "MiB": 1024**2, "GiB": 1024**3, "TiB": 1024**4,
        "kB": 1000, "MB": 1000**2, "GB": 1000**3,
    }
    usage = float(number) * (bytes_per_unit[unit] / 1024**2)
    if not math.isfinite(usage) or (usage == 0 and re.fullmatch(r"0(?:\.0+)?\s*B", limit.strip())):
        return None
    return usage


def container_group(name):
    if name.startswith("buildx_buildkit_picus-"):
        return "", "shared"
    if not name.startswith("picus-"):
        return "", "other"
    release = re.search(r"(?<=-)(?:v?([0-9]+\.[0-9]+\.[0-9]+)(?:-rc\.?([0-9]+))?|rc\.?([0-9]+))(?=-|$)", name)
    version = ""
    if release:
        stable, candidate, short_candidate = release.groups()
        if stable:
            version = f"v{stable}"
            if candidate:
                version += f"-rc.{candidate}"
        else:
            version = f"rc{short_candidate}"
    if name.endswith(("-preview", "-app")):
        return version, "preview"
    if version or name.endswith(("-db", "-pg")) or re.fullmatch(r"picus-gate-pg-[0-9]+", name):
        return version, "support"
    return "", "shared"


def report(rows, inventory):
    groups = {}
    for name, value in rows:
        group = container_group(name)
        count, total, missing = groups.get(group, (0, 0.0, 0))
        if inventory:
            usage = used_mib(value)
            if usage is None:
                missing += 1
            else:
                total += usage
        groups[group] = (count + 1, total, missing)

    previews = {version: group[0] for (version, role), group in groups.items() if role == "preview"}
    unversioned = previews.pop("", 0)
    print(f"运行中容器 {len(rows)} 个，Picus 版本预览 {sum(previews.values())} 个，未标版本应用 {unversioned} 个", flush=True)
    versions = sorted(previews)
    if len(versions) >= 2:
        print(f"多个版本的 Picus 预览应用正在同时运行（{', '.join(versions)}）", flush=True)
    if inventory:
        labels = {"preview": "预览应用", "support": "配套服务", "shared": "共享基础设施", "other": "其他容器"}
        for (version, role), (count, total, missing) in sorted(groups.items()):
            label = labels[role]
            if role in ("preview", "support"):
                label = f"{version or '未标版本'} {label}"
            usage = f"{total:.6g} MiB" if count > missing else "未知"
            print(f"{label} {count} 个，已采样内存 {usage}，缺失样本 {missing} 个", flush=True)
    return sum(missing for _, _, missing in groups.values())


def check(inventory=False, budget_mib=0):
    if "vmware-vmx.exe" in read("tasklist.exe", "/FI", "IMAGENAME eq vmware-vmx.exe", "/NH", encoding="mbcs").lower():
        raise ValueError("检测到 VMware 虚拟机进程")
    running = read("wsl.exe", "--list", "--running", "--quiet", encoding="utf-16-le").splitlines()
    if "docker-desktop" not in running:
        raise ValueError("Docker Desktop 的 WSL 环境未运行")
    memory = read("wsl.exe", "-d", "docker-desktop", "--exec", "cat", "/proc/meminfo")
    try:
        fields = {line.split(":")[0]: int(line.split()[1]) // 1024 for line in memory.splitlines()}
        available, swap, swap_total = fields["MemAvailable"], fields["SwapFree"], fields["SwapTotal"]
    except (ValueError, IndexError, KeyError):
        raise ValueError("读取本机环境异常") from None
    print(f"WSL 可用内存 {available} MiB，剩余交换空间 {swap} MiB", flush=True)
    required = max(3072, budget_mib + 1536)
    low_memory = available < required or (swap_total and swap < min(1024, swap_total))
    low_memory_reason = f"资源紧张，本次至少需要 {required} MiB 可用内存及充足的交换空间"
    if low_memory and not inventory:
        raise ValueError(low_memory_reason)
    endpoint = json.loads(read("docker", "context", "inspect", "--format", "{{json .Endpoints.docker.Host}}"))
    if endpoint not in ("npipe:////./pipe/dockerDesktopLinuxEngine", "npipe:////./pipe/docker_engine"):
        raise ValueError("当前 Docker 上下文并非本机 Desktop")
    if inventory:
        stats = read("docker", "--host", endpoint, "stats", "--no-stream", "--format", "{{.Name}}\t{{.MemUsage}}")
        rows = []
        for line in stats.splitlines():
            name, _, value = line.partition("\t")
            rows.append((name, value))
    else:
        names = read("docker", "--host", endpoint, "ps", "--format", "{{.Names}}").splitlines()
        rows = [(name, None) for name in names]
    missing = report(rows, inventory)
    if low_memory:
        raise ValueError(low_memory_reason)
    if missing:
        raise ValueError("容器内存样本缺失")
    return endpoint


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--inventory", action="store_true", help="列出各组运行容器和内存用量")
    parser.add_argument("--budget-mib", type=int, default=0, help="计划新增容器的总内存上限（MiB）")
    args = parser.parse_args()
    if args.budget_mib < 0:
        parser.error("内存预算不能为负数")
    try:
        check(inventory=args.inventory, budget_mib=args.budget_mib)
    except (OSError, subprocess.SubprocessError, ValueError, KeyError) as exc:
        reason = str(exc) if type(exc) is ValueError else "读取本机环境异常"
        sys.exit(f"预检未通过，{reason}")
