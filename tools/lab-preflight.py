"""在 Windows 上只读检查本机 Docker Desktop 演练资源，不启动已停止的 WSL 发行版。"""

import json
import subprocess
import sys


def read(*command, encoding="utf-8"):
    result = subprocess.run(command, capture_output=True, timeout=8, check=True)
    return result.stdout.decode(encoding).strip()


def check():
    if "vmware-vmx.exe" in read("tasklist.exe", "/FI", "IMAGENAME eq vmware-vmx.exe", "/NH", encoding="mbcs").lower():
        raise ValueError("检测到 VMware 虚拟机进程")
    running = read("wsl.exe", "--list", "--running", "--quiet", encoding="utf-16-le").splitlines()
    if "docker-desktop" not in running:
        raise ValueError("Docker Desktop 的 WSL 环境未运行")
    memory = read("wsl.exe", "-d", "docker-desktop", "--exec", "cat", "/proc/meminfo")
    fields = {line.split(":")[0]: int(line.split()[1]) // 1024 for line in memory.splitlines()}
    available, swap = fields["MemAvailable"], fields["SwapFree"]
    print(f"WSL 可用内存 {available} MiB，剩余交换空间 {swap} MiB", flush=True)
    if available < 3072 or (fields["SwapTotal"] and swap < 1024):
        raise ValueError("资源紧张，建议错峰执行整栈门禁和离线构建")
    endpoint = json.loads(read("docker", "context", "inspect", "--format", "{{json .Endpoints.docker.Host}}"))
    if endpoint not in ("npipe:////./pipe/dockerDesktopLinuxEngine", "npipe:////./pipe/docker_engine"):
        raise ValueError("当前 Docker 上下文并非本机 Desktop")
    names = read("docker", "--host", endpoint, "ps", "--format", "{{.Names}}").splitlines()
    previews = [name for name in names if name.startswith("picus-") and name.endswith("-preview")]
    print(f"容器运行中 {len(names)} 个，其中 Picus 预览应用 {len(previews)} 个")


if __name__ == "__main__":
    try:
        check()
    except (OSError, subprocess.SubprocessError, ValueError, KeyError) as exc:
        reason = str(exc) if type(exc) is ValueError else "读取本机环境异常"
        sys.exit(f"预检未通过，{reason}")
