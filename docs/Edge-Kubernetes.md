# 在 Kubernetes 里部署 Edge

Edge 以 DaemonSet 运行，每个节点一个，只读采集节点自己的资源，只主动连出到 Picus，不开任何入站端口。控制台「Edge 设置」里的「Kubernetes」页签会按你填的参数生成安装命令。

## 前提

- 集群每个节点都能访问 Picus 的地址（Edge 只出不进）。
- 节点拉得到 Edge 镜像。仓库里的 `deploy/Dockerfile` 有 `edge` 构建目标，自己构建并推到你的镜像仓库：

  ```bash
  docker build -f deploy/Dockerfile --target edge -t <仓库>/picus-edge:<版本> .
  docker push <仓库>/picus-edge:<版本>
  ```

  镜像要和平台版本相近；私有仓库自行配置拉取凭据。
- 有权限创建命名空间、Secret、DaemonSet 的 `kubectl`。

## 安装

在控制台「Edge 设置」的「Kubernetes」页签里填 Edge 镜像、节点数上限，点「生成令牌」，复制命令。等价于三步：

```bash
kubectl create namespace picus-edge
kubectl -n picus-edge create secret generic picus-edge-enroll --from-literal=token=<令牌>
kubectl apply -f "https://<平台>/api/v1/devices/edge/daemonset.yaml?server=https%3A%2F%2F<平台>&image=<镜像>"
```

- 令牌可用次数等于节点数上限，24 小时内有效；每个节点注册一次用掉一次。
- 清单由平台按参数生成，不含任何秘密，可以先 `curl` 下来审阅。参数：`server`（平台地址，必填）、`image`（必填）、`namespace`（默认 `picus-edge`；改了之后上面的 `kubectl` 命令里的命名空间也要同步改）、`container_socket`（可选，见下）。
- 几十秒后，节点会出现在控制台的资源页。

## 清单里的权限为什么需要

| 项 | 原因 |
|---|---|
| 不建 Role / ClusterRole，不挂 ServiceAccount 令牌 | Edge 不调用 Kubernetes API，零权限就够。集群资源由控制台「Kubernetes」模块自己的只读清单负责 |
| 没有 Service、hostPort、containerPort | Edge 只主动外连，不接收任何连接 |
| `hostNetwork: true` | 看到节点自己的网卡、监听端口和连接；这不会打开端口 |
| `hostPID: true` | 把监听端口对应到节点上的进程名 |
| 以 root 运行 | 读取其他用户进程的套接字归属，以及容器运行时的套接字 |
| `SYS_PTRACE`、`DAC_READ_SEARCH` | 读取其他进程的信息与文件；其余能力全部去掉，不开 `privileged`，禁止提权，根文件系统只读，seccomp 用 RuntimeDefault |
| hostPath `/var/lib/picus-edge`（可写） | 各节点保存自己的设备凭据（0600），Pod 重建后不用重新注册 |
| hostPath `/etc/os-release`（只读） | 报告节点自己的操作系统，而不是镜像的 |
| tolerations `Exists` | 控制面节点、有污点的节点也安装 |
| 命名空间带 `pod-security.kubernetes.io/enforce: privileged` | 上面几项会被 Pod Security 的 baseline 和 restricted 级别拒绝 |

## 开启容器采集（可选）

在 `container_socket` 填节点上容器运行时的套接字路径，例如 `/run/containerd/containerd.sock`。填了才采集容器，清单会：

- 设置 `PICUS_EDGE_COLLECT_CONTAINERS=true` 与 `PICUS_EDGE_CONTAINER_SOCKET`；
- 把套接字所在目录只读挂进同一路径（挂目录而不是文件，运行时重启后套接字换了也能连上）。套接字直接放在 `/run` 或 `/var/run` 下时（如 `/var/run/docker.sock`）只挂这一个套接字文件，免得把节点上其它套接字一并带进来；这种情况下运行时重启后要重建 Edge 的 Pod。

含义：这等于让 Edge 能访问该运行时。套接字不能直接放在根目录下。

## 凭据放在哪里

- 注册令牌：Kubernetes Secret `picus-edge-enroll`，清单只引用它（`optional`），不写进清单正文。节点注册完以后可以删掉 Secret，Pod 不受影响。
- 设备凭据：各节点的 `/var/lib/picus-edge`，权限 0600，只有该节点的 Edge 持有。
- 平台只存令牌和设备凭据的哈希。

## 新增节点

新节点加入集群后，DaemonSet 会自动在上面起 Pod。若 Secret 已删除，或令牌过期、次数已用完，先在控制台重新生成令牌，再更新 Secret：

```bash
kubectl -n picus-edge create secret generic picus-edge-enroll --from-literal=token=<新令牌> --dry-run=client -o yaml | kubectl apply -f -
kubectl -n picus-edge rollout restart daemonset/picus-edge
```

已经注册过的节点凭据在本地，不受影响。

## 升级

改镜像参数后重新 `kubectl apply -f` 同一个地址。滚动更新，同一时间最多一个节点的 Edge 重启。

## 卸载

1. 删除工作负载：`kubectl delete -f "<安装时的清单地址>"`，或直接 `kubectl delete namespace picus-edge`（连同 Secret 一起删）。
2. 每个节点上删除 `/var/lib/picus-edge`，设备凭据随之清除。
3. 在控制台资源页移除这些设备，平台侧的凭据立即作废。
4. 若 Secret 在别的命名空间或单独保留，一并删除：`kubectl -n picus-edge delete secret picus-edge-enroll`。

## 已知限制

- 磁盘信息是容器视角：Edge 看到的是自己容器的挂载，不是节点的全部磁盘。
- 没有在真实集群上验证。清单只做了静态校验（能按 Kubernetes 类型严格解码、安全属性成立）。
