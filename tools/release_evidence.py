"""Check the observed package cycle and qualify component support for this release."""

import hashlib
from pathlib import Path
import re
import sys


def distribution_changes(current, previous):
    """A predecessor without an inventory is not an empty release."""
    return {"added": sorted(current.keys() - previous.keys()) if previous is not None else None,
            "removed": sorted(previous.keys() - current.keys()) if previous is not None else None}


def check_cycle(rows, previous, candidate):
    """Compare every observation with the fixed fixture and both source trees."""
    expected = [
        ("fresh", candidate, "clean"),
        ("previous", previous, "before"),
        ("upgrade", candidate, "before"),
        ("changed", candidate, "changed"),
        ("rollback", previous, "before"),
        ("reupgrade", candidate, "before"),
    ]
    if len(rows) != len(expected):
        raise ValueError("缺少断网安装、升级、回滚或再升级记录")
    images = {}
    authorization = "20261228110400"
    for row, (stage, source, value) in zip(rows, expected):
        version = source["version"]
        image = row["image"]
        required = "legacy" if source["probe"] == "healthz" else "ready"
        # Old installations have no revision. Crossing the migration must deny
        # replay (-1); a row inserted after the migration keeps its default (0).
        revision = "legacy"
        if authorization in source["migrations"].split(","):
            revision = "0" if authorization in previous["migrations"].split(",") else "-1"
        delivery = "" if stage == "fresh" else f"release-{value}|failed|f|{revision}"
        if (row["stage"] != stage or row["version"] != version or row["state"] != required
                or not re.fullmatch(r"sha256:[0-9a-f]{64}", image)
                or (source is candidate and image != candidate["image_id"])
                or row.get("image_lock_digest") != source.get("image_lock_digest", "-")
                or images.setdefault(version, image) != image
                or row["fixture"] != "release-" + value + "|fixture|2026-01-02 03:04:05"
                or row["delivery"] != delivery
                or row["migrations"] != source["migrations"]):
            raise ValueError(stage + " 的版本、就绪状态、镜像、固定数据或迁移序列不匹配")
    if len(set(images.values())) != 2:
        raise ValueError("新旧平台运行的是同一镜像")


def components(markdown):
    # Use the supported rows themselves, including version limits. Excluded directories are not claims.
    aliases = {"PostgreSQL": "postgres", "MySQL Router (REST)": "mysqlrouter",
               "OpenTelemetry Collector": "otel-collector", "ZooKeeper AdminServer": "zookeeper-admin"}
    entries = {}
    total = None
    for line in markdown.splitlines():
        if not line.startswith("|"):
            continue
        cells = [cell.strip() for cell in line.strip("|").split("|")]
        if cells[0] == "**合计**":
            total = int(cells[1].strip("*"))
            break
        if len(cells) != 4 or not cells[1].isdecimal():
            continue
        name = cells[0].split(" / ")[0]
        key = aliases.get(name, name.lower().replace(" ", "-"))
        if not re.fullmatch("[a-z0-9-]+", key) or key in entries or not cells[2]:
            raise ValueError("支持清单包含重复或异常的组件 " + name)
        entries[key] = cells
    if not entries or total != sum(int(cells[1]) for cells in entries.values()):
        raise ValueError("支持清单不完整或操作合计不符")
    return entries


def operation_catalog(text):
    catalog = {}
    for component, name in re.findall(r"^- id: ([a-z0-9-]+)\.([a-z0-9_]+)$", text, re.MULTILINE):
        catalog.setdefault(component, set()).add(name)
    return catalog


def operation_rows(lines, supported, catalog):
    """Use the same operation identities for gate runs and final release evidence."""
    rows = []
    for line in lines[2:]:
        if not line.strip():
            continue
        component, version, op, _, result, _ = [c.strip() for c in line.strip("|").split("|")]
        # Core emits component.name, S2 emits name or name/fixture. The same file also
        # includes Pending research notes and observations that aren't operations.
        name = op.partition("/")[0].removeprefix(component + ".")
        if component not in supported or name not in catalog.get(component, ()):
            continue
        if not version or not result or result.startswith("失败"):
            raise ValueError("真实依赖记录不完整或含失败项")
        rows.append((component, version, name, result))
    if not any(row[-1] == "通过" for row in rows):
        raise ValueError("真实依赖记录中没有支持范围内的目录操作通过，请检查筛选条件与夹具")
    return rows


def coverage(current, prior, prior_tag, commit, reason, reviewed, records, catalog):
    """Only passed operations count. Carry untested scope from unchanged prior rows explicitly."""
    supported, inherited = components(current), components(prior)
    seen, reports = {}, {}
    if set(reviewed) - supported.keys():
        raise ValueError("复核的组件不在支持清单中")
    for path in records:
        if (path.is_symlink() or not path.is_file() or path.name in reports
                or not re.fullmatch(r"skill-clients-(core|s2a|s2b)\.[a-zA-Z0-9]+", path.name)):
            raise ValueError("真实依赖记录路径异常或重复")
        data = path.read_bytes()
        lines = data.decode().splitlines()
        profile = path.name.split(".")[0].split("-")[-1]
        if not lines or lines[-1] != f"<!-- picus-it {commit} {profile} -->":
            raise ValueError("真实依赖记录未通过或不属于当前提交")
        for component, version, op, result in operation_rows(lines[:-1], supported, catalog):
            item = seen.setdefault(component, {"passed": set(), "versions": set(), "skipped": set(), "reports": set()})
            item["reports"].add(path.name)
            if result == "通过":
                item["versions"].add(version)
                item["passed"].add(op)
            else:
                item["skipped"].add(result)
        reports[path.name] = hashlib.sha256(data).hexdigest()
    items = {}
    for key, cells in supported.items():
        observed = seen.get(key, {})
        item = {"supported_versions": cells[2], "observed_versions": sorted(observed.get("versions", ())),
                "passed_operations": sorted(observed.get("passed", ())),
                "reports": sorted(observed.get("reports", ())), "skips": sorted(observed.get("skipped", ()))}
        if key in reviewed:
            if (len(item["passed_operations"]) != int(cells[1])
                    or set(item["passed_operations"]) != catalog.get(key)
                    or set(item["skips"]) - {"版本不适用"}):
                raise ValueError(key + " 的实测操作不足或存在未核实验收项")
            item["source"] = "reviewed"
        else:
            if cells != inherited.get(key) or not reason.strip():
                raise ValueError(key + " 需要本次实测和人工复核，或明确沿用未变更的上版范围及理由")
            item["source"] = prior_tag
        items[key] = item
    return {"carry_reason": reason, "reviewed": sorted(set(reviewed)), "records": reports, "items": items}


if __name__ == "__main__":
    root = Path(__file__).resolve().parents[1]
    try:
        table = components((root / "docs/支持的组件.md").read_text(encoding="utf-8"))
        ops = operation_catalog("\n".join(p.read_text(encoding="utf-8")
                                          for p in (root / "server/internal/skillops/ops").glob("*.yaml")))
        operation_rows(Path(sys.argv[1]).read_text(encoding="utf-8").splitlines(), table, ops)
    except (OSError, ValueError) as exc:
        sys.exit("组件实测核验中止：" + str(exc))
