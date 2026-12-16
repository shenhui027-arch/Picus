"""在本机运行有明确资源归属的 Picus 隔离演练。"""

import argparse
import os
from pathlib import Path
import re
import runpy
import secrets
import subprocess
import sys

preflight = runpy.run_path(str(Path(__file__).with_name("lab-preflight.py")))


def retire(endpoint, run_id):
    """只按本次随机标签、名字及完整 ID 回收临时容器和网络。"""
    docker = ("docker", "--host", endpoint)
    label = "label=picus.lab.run=" + run_id
    prefix = f"picus-lab-{run_id}-"
    for query, remove in [
        (("ps", "-a"), ("rm", "-fv")),
        (("network", "ls"), ("network", "rm")),
    ]:
        def owned():
            rows = preflight["read"](*docker, *query, "--no-trunc", "--filter", label,
                                     "--format", "{{.ID}} {{.Names}}" if query[0] == "ps" else "{{.ID}} {{.Name}}")
            ids = []
            for row in rows.splitlines():
                identity, name = row.split()
                if not re.fullmatch("[0-9a-f]{64}", identity) or not name.startswith(prefix):
                    raise ValueError("演练资源归属不一致，已停止清理")
                ids.append(identity)
            return ids

        ids = owned()
        if ids:
            subprocess.run([*docker, *remove, *ids], check=True, timeout=45)
            if owned():
                raise RuntimeError("演练资源仍存在")


def run(command, budget_mib, timeout):
    endpoint = preflight["check"](budget_mib=budget_mib)
    run_id = secrets.token_hex(12)
    print(f"Picus 演练 {run_id}", flush=True)
    env = dict(os.environ, DOCKER_HOST=endpoint, PICUS_LAB_RUN_ID=run_id)
    env.pop("DOCKER_CONTEXT", None)
    try:
        return subprocess.run(command, env=env, timeout=timeout).returncode
    finally:
        retire(endpoint, run_id)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--budget-mib", required=True, type=int)
    parser.add_argument("--timeout", required=True, type=int, help="最长运行秒数")
    parser.add_argument("command", nargs=argparse.REMAINDER)
    args = parser.parse_args()
    if args.budget_mib <= 0 or args.timeout <= 0 or not args.command:
        parser.error("请指定正数预算、时限和演练命令")
    try:
        sys.exit(run(args.command, args.budget_mib, args.timeout))
    except (OSError, subprocess.SubprocessError, ValueError, RuntimeError) as exc:
        sys.exit(f"演练未完成，请按运行编号核查资源。{type(exc).__name__}")
