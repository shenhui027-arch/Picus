---
type: Runbook
owner: 平台组
updated: 2026-08-11
---

# Kubernetes 节点 NotReady 处理

适用于自建 Kubernetes 1.26 及以上集群，容器运行时为 containerd。当告警 `kube_node_status_condition{condition="Ready",status="true"} == 0` 持续 2 分钟以上，或 `kubectl get nodes` 显示节点 `NotReady` 时，按本文处理。

## 1. 现象与影响

- `kubectl get nodes` 中节点状态为 `NotReady` 或 `NotReady,SchedulingDisabled`。
- 节点上的 Pod 在约 5 分钟后（默认 `tolerationSeconds=300` 的 `node.kubernetes.io/unreachable` 污点）被控制器驱逐并在其他节点重建。
- 有本地存储（`hostPath`、`local PV`）的 Pod 无法自动迁移。
- 若多个节点同时 NotReady，可能是控制面、网络或证书的共性问题，应立即升级。

> 注意：先判断是单节点问题还是批量问题。如果同一时间有三个以上节点 NotReady，或超过总节点数 20%，不要逐个 drain，先排查共性原因（控制面、CNI、时间同步、证书）。

## 2. 第一步：看节点与 Conditions

```bash
kubectl get nodes -o wide
kubectl describe node node-10-30-2-15
```

重点看 `Conditions` 段：

| Condition | 正常值 | 异常含义 | 常见原因 |
| --- | --- | --- | --- |
| `Ready` | True | kubelet 不健康或失联 | kubelet 停止、运行时故障、网络断开 |
| `MemoryPressure` | False | 节点可用内存低于驱逐阈值 | Pod 未设 limit、内存泄漏 |
| `DiskPressure` | False | 磁盘或 inode 低于阈值（默认 `nodefs.available<10%`） | 镜像、日志占满 |
| `PIDPressure` | False | 进程数接近上限 | fork 炸弹、僵尸进程 |
| `NetworkUnavailable` | False | CNI 未就绪 | CNI 插件崩溃、路由未配置 |

同时看 `Events` 段与 `Taints`，若出现 `node.kubernetes.io/unreachable`，说明控制面已经收不到 kubelet 心跳（默认每 10 秒上报，`node-monitor-grace-period` 为 40 秒）。

## 3. 登录节点检查 kubelet 与运行时

```bash
ssh ops@10.30.2.15
systemctl status kubelet --no-pager
journalctl -u kubelet --since "30 min ago" --no-pager | tail -100
systemctl status containerd --no-pager
journalctl -u containerd --since "30 min ago" --no-pager | tail -50
crictl ps | head
```

常见日志与含义：

| 日志关键字 | 含义 | 处置 |
| --- | --- | --- |
| `PLEG is not healthy` | 运行时响应慢或容器数过多 | 重启 containerd，检查磁盘 IO |
| `Failed to connect to apiserver` | 节点到控制面不通 | 检查网络、负载均衡 `10.30.0.10:6443` |
| `x509: certificate has expired` | kubelet 客户端证书过期 | 第 5 节 |
| `eviction manager: attempting to reclaim` | 触发驱逐 | 释放磁盘或内存 |
| `network plugin is not ready` | CNI 未就绪 | 检查 CNI Pod 与 `/etc/cni/net.d` |

## 4. 按 Condition 分别处置

### 4.1 DiskPressure

```bash
df -h /var/lib/kubelet /var/lib/containerd
df -i /var/lib/containerd
crictl images | wc -l
crictl rmi --prune
```

`crictl rmi --prune` 只删除未被使用的镜像。如需调整驱逐阈值，在 kubelet 配置的 `evictionHard` 中设置，例如 `imagefs.available: "15%"`。

### 4.2 MemoryPressure 与 PIDPressure

```bash
free -m
ps aux --sort=-%mem | head -10
cat /proc/sys/kernel/pid_max
ps -eLf | wc -l
kubectl top pod -A --sort-by=memory | head -20
```

找出没有 `resources.limits` 的 Pod，要求业务补齐。PID 问题可在 kubelet 设置 `podPidsLimit: 4096` 防止单个 Pod 耗尽。

### 4.3 NetworkUnavailable

```bash
kubectl -n kube-system get pods -o wide | grep -E 'calico|flannel|cilium'
ls /etc/cni/net.d/
ip route | head
```

CNI Pod 异常时，查看其日志后删除该 Pod 让 DaemonSet 重建，不要直接重启节点。

### 4.4 kubelet 本身停止

```bash
systemctl restart kubelet
journalctl -u kubelet -f
```

重启后 1 分钟内应恢复 Ready。若反复崩溃，检查 `/var/lib/kubelet/config.yaml` 是否被改坏，以及 swap 是否被打开（`swapoff -a`，且 `/etc/fstab` 中应注释 swap）。

## 5. 证书过期

在控制面节点检查：

```bash
kubeadm certs check-expiration
```

在工作节点检查 kubelet 证书：

```bash
openssl x509 -in /var/lib/kubelet/pki/kubelet-client-current.pem -noout -dates
```

处置：

1. 控制面证书过期：`kubeadm certs renew all`，然后重启 `kube-apiserver`、`kube-controller-manager`、`kube-scheduler` 静态 Pod（移动 `/etc/kubernetes/manifests` 下清单文件再移回）。
2. kubelet 客户端证书未自动轮转：确认 kubelet 配置中 `rotateCertificates: true`，并批准待处理的 CSR：`kubectl get csr` 与 `kubectl certificate approve <name>`。
3. 检查节点时间：`timedatectl`，时间偏差超过数分钟会让证书校验失败，必要时 `chronyc makestep`。

## 6. cordon 与 drain 的安全做法

确认节点短时间无法恢复、需要把负载迁走时才执行。

```bash
kubectl cordon node-10-30-2-15
kubectl get pods -A -o wide --field-selector spec.nodeName=node-10-30-2-15
kubectl drain node-10-30-2-15 --ignore-daemonsets --delete-emptydir-data --timeout=300s
```

安全检查清单：

1. drain 前确认集群剩余节点有足够的 CPU 与内存，避免迁移后引发连锁 Pending。
2. 检查 PodDisruptionBudget：`kubectl get pdb -A`。如果 `ALLOWED DISRUPTIONS` 为 0，drain 会一直等待，这是保护机制，不要用 `--disable-eviction` 绕过，应联系业务方确认。
3. 有 `local PV` 或 `hostPath` 数据的有状态 Pod，drain 前通知对应业务负责人。
4. 单副本的 Deployment 会短暂中断，先扩到 2 副本再 drain。
5. `--force` 仅用于没有控制器的裸 Pod，并先确认它们可以丢弃。

> 注意：`kubectl delete node` 只会删除对象，不会清理节点上的进程。节点恢复后 kubelet 会重新注册，但标签与污点需要重新设置。

## 7. 恢复后验证

```bash
kubectl get nodes
kubectl uncordon node-10-30-2-15
kubectl describe node node-10-30-2-15 | sed -n '/Conditions:/,/Addresses:/p'
kubectl get pods -A -o wide | grep -vE 'Running|Completed'
```

验证项：

- 节点 `Ready=True` 且连续观察 10 分钟无抖动。
- 五项 Conditions 均为预期值。
- `kube-system` 下 CNI、`kube-proxy`、监控 agent 均 Running。
- 业务 Deployment 的 `READY` 副本数恢复，无持续 `CrashLoopBackOff`。
- 把根因写入工单：磁盘、内存、证书、网络或运行时。

## 8. 升级与联系

- 15 分钟内无法恢复单个节点，且该节点承载有状态服务：升级给平台组值班工程师。
- 批量节点 NotReady 或 `kube-apiserver` 不可用：直接升级给平台组负责人，并通知运维部值班经理。
- 涉及存储（Ceph、NFS）问题：同步存储组值班。
