"""输出隔离演练用的结算链路和 Alertmanager 通知，不连接任何站点。"""

import argparse
import json
from datetime import datetime, timedelta, timezone


def checkout(end, *, with_hosts=False):
    def at(minutes):
        return (end - timedelta(minutes=minutes)).isoformat().replace("+00:00", "Z")

    # 先发生下游延迟，随后支付超时、结算失败。告警时间不能单独证明因果关系。
    services = [
        ("lab-ledger", "LedgerSlow", "账本写入延迟升高", 9),
        ("lab-payment", "PaymentTimeout", "支付调用超时", 8),
        ("lab-checkout", "CheckoutErrors", "结算错误率升高", 7),
    ]

    if with_hosts:
        services.append(("lab-redis", "RedisLatency", "Redis 命令延迟升高", 10))
    hosts = ("hadoop103", "hadoop102", "hadoop101", "hadoop103")

    def notification(index, *, recovered=None, reopened=False):
        service, rule, title, start = services[index]
        labels = dict(alertname=rule, service=service, namespace="checkout-lab",
                      instance=f"{service}:8080", incident_key=f"lab-{rule}", severity="high")
        if with_hosts:
            labels.update(host_name=hosts[index], instance=f"{hosts[index]}:{6379 if index == 3 else 8080}",
                          namespace="checkout-hosts", incident_key=f"lab-hosts-{rule}")
        alert = dict(status="resolved" if recovered is not None else "firing",
                     fingerprint=f"{labels['namespace']}-{index}", labels=labels,
                     annotations={"summary": f"[演练] {title}"},
                     startsAt=at(1 if reopened else start))
        if recovered is not None:
            alert["endsAt"] = at(recovered)
        return dict(groupLabels=labels, commonLabels=labels, commonAnnotations=alert["annotations"],
                    alerts=[alert])

    scenario = {
        "synthetic": True,
        "dependencies": [{"client": services[i][0], "server": services[i - 1][0]} for i in (2, 1)],
        "steps": [
            *[{"phase": "firing", "payload": notification(i)} for i in range(3)],
            {"phase": "duplicate", "payload": notification(2)},
            *[{"phase": "resolved", "payload": notification(i, recovered=4 - i)} for i in range(3)],
            {"phase": "reopened", "payload": notification(2, reopened=True)},
            {"phase": "late", "payload": notification(2, recovered=2)},
            {"phase": "recovered", "payload": notification(2, reopened=True, recovered=0)},
        ],
    }
    if with_hosts:
        scenario["dependencies"].append({"client": "lab-ledger", "server": "lab-redis"})
        scenario["steps"].insert(0, {"phase": "firing", "payload": notification(3)})
        scenario["steps"].insert(5, {"phase": "resolved", "payload": notification(3, recovered=5)})
    return scenario


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--with-hosts", action="store_true", help="加入三台演练主机和 Redis 延迟告警")
    args = parser.parse_args()
    print(json.dumps(checkout(datetime.now(timezone.utc), with_hosts=args.with_hosts), ensure_ascii=False, indent=2))
