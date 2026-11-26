# 在 Kubernetes 里部署 Edge

Edge 以 DaemonSet 运行，每个节点一个，上报节点的资产信息。Edge 只主动连出到 Picus，不开入站端口。控制台「Edge 代理」设置页的「Kubernetes」页签会生成令牌和清单。

**先读权限一节：这个 Pod 等同于节点 root。**

## 前提

- 平台的 `application.yaml` 里配置了 `server.public_url`（节点访问 Picus 用的地址）。`edge.image` 留空时，清单引用 `picus/picus-edge:<Edge 版本>`，加上已配置的 `deploy.registry` 前缀，版本来自平台包的 `EDGE_VERSION`。地址或镜像缺失时，下载清单会返回 409（`devices.daemonset_not_configured`）。`server.public_url` 要用节点和集群 DNS 都能解析的名字或 IP。`http://` 会让凭据和上报数据明文传输，只应在可信内网里使用。
- 集群每个节点都能访问 `server.public_url`，并能从内网仓库或本地运行时取得 Edge 镜像。Edge 与平台同版本号发布。平台包的 `edge/` 和独立目录 `dist/picus-edge-<Edge 版本>/` 都提供双架构 `picus-edge-<Edge 版本>-oci.tar` 和按架构导入的 `picus-edge-<Edge 版本>-linux-<架构>.tar.gz`。见下节。
- 有权限创建命名空间、Secret、DaemonSet 的 `kubectl`。

## 离线安装：导入 Edge 镜像

可以把 OCI 索引推到内网仓库，也可以按节点架构直接导入运行时。

**推到内网镜像仓库**。在解开的平台包目录运行，`skopeo copy --all` 会保留两种架构。

```bash
ev=$(cat EDGE_VERSION)
image=registry.example.com/picus/picus-edge
skopeo copy --all "oci-archive:edge/picus-edge-$ev-oci.tar" "docker://$image:$ev"
docker buildx imagetools inspect "$image:$ev"
```

平台按部署文档用 `--registry registry.example.com` 安装时，`edge.image` 留空即可使用上面推送的标签。要固定索引摘要，可将 `edge.image` 设为 `registry.example.com/picus/picus-edge@sha256:<摘要>`，然后执行 `sudo sh /opt/picus/install.sh apply`。私有仓库要认证时需给集群配置拉取凭据。

**直接导入每个节点的容器运行时**。把对应架构的归档拷到节点上，根据运行时选一条命令。新增节点也要导入。

```bash
ev=0.1.0    # 取平台包 EDGE_VERSION 中的版本
arch=amd64  # 按节点架构选 amd64 或 arm64
archive="picus-edge-$ev-linux-$arch.tar.gz"
gunzip -c "$archive" | ctr -n k8s.io images import -
gunzip -c "$archive" | k3s ctr images import -
docker load -i "$archive"
```

导入后的名字是 `docker.io/picus/picus-edge:<Edge 版本>`，可以用 `crictl images | grep picus-edge` 核对。若平台配置了仓库前缀或要用别的版本，在 `edge.image` 中填写与已导入镜像一致的引用。

从源码构建本机架构的 Edge 镜像可用 `docker build -f deploy/Dockerfile --target edge --build-arg EDGE_VERSION="$ev" -t "picus/picus-edge:$ev" .`，其中 `ev` 为 Edge 版本。

## 不要与主机版 Edge 混装

已装主机版的节点也可以再跑 DaemonSet 版：平台按机器标识把两个 Edge 归成一台设备，DaemonSet 版只负责容器、Pod 和 Kubernetes 视图，主机采集、终端和动作仍由主机版做。分工见[同一节点装两种 Edge](部署.md#同一节点装两种-edge)。DaemonSet 的设备凭据放在节点的 `/var/lib/picus-edge-k8s`，主机版的放在 `/var/lib/picus-edge`。

## 安装

1. 在控制台「Edge 代理」设置页的「Kubernetes」页签填节点数上限（含控制面节点，没填合法数字不能生成令牌），需要容器采集时填容器运行时套接字。
2. 点「生成令牌」，再点「下载清单」，得到 `picus-edge.yaml`。清单接口需要管理员登录，所以不能再 `kubectl apply -f <URL>`，要先在控制台下载。
3. 执行三条命令：

   ```bash
   kubectl create namespace picus-edge
   kubectl -n picus-edge create secret generic picus-edge-enroll --from-file=token=/dev/stdin
   kubectl apply -f picus-edge.yaml
   ```

   第二条从标准输入读令牌（不进 shell 历史）：执行后粘贴控制台里显示的令牌，再按 Ctrl+D。Windows 上的 `kubectl.exe` 读不了 `/dev/stdin`（报 `error reading /proc/self/fd/0`），改用一个临时文件 `--from-file=token=<文件>`，建好 Secret 后删掉文件。第三条会提示命名空间缺 `last-applied-configuration` 注解，这是因为命名空间由第一条建出、清单里又声明了一次，无害。
4. 几十秒后，节点会出现在控制台的资源页。

清单由平台按配置生成，不含任何秘密，可以先审阅。接口参数：`namespace`（默认 `picus-edge`；改了之后上面命令里的命名空间也要同步改）、`container_socket`（可选，见下）。

## 令牌

- 令牌可用次数等于填的节点数上限，24 小时内有效；每个节点注册一次用掉一次。
- `tolerations: Exists` 会让控制面节点和带污点的节点也装上，节点数上限要把它们算进去，否则后面的节点会因次数用完而注册失败。
- 令牌在有效期内、次数用完前一直有效，并留在 Secret 里。装完后可以在控制台「Edge 代理」设置页的「注册令牌」里撤销，也可以删掉 Secret。撤销只影响还没注册的机器，已经接入的不受影响。
- 在页签里点「重新生成」会先作废上一个令牌，再创建新的。

## 权限：这个 Pod 等同于节点 root

uid 0 + `hostPID` + `SYS_PTRACE` + `DAC_READ_SEARCH` 可以经 `/proc/<pid>/root` 读到节点上的文件，包括 kubelet 的证书、其它 Pod 挂载的 Secret。Edge 进程本身就是边界：它只做只读采集，但装它等于信任这个镜像和平台。

| 项 | 为哪项采集需要 |
|---|---|
| 不建 Role / ClusterRole，不挂 ServiceAccount 令牌 | Edge 不调用 Kubernetes API，不需要集群权限。集群资源由控制台「Kubernetes」模块自己的只读清单负责 |
| 没有 Service、hostPort、containerPort | Edge 只主动外连，不接收任何连接 |
| `hostNetwork: true` | 节点自己的监听端口、连接、网卡；这不会打开端口 |
| `hostPID: true` + `SYS_PTRACE` + `DAC_READ_SEARCH` | 把监听端口对应到其它用户、其它进程的进程名。去掉它们端口仍会上报，只是进程名为空，服务页按进程名的判断会失效 |
| 默认不给 `SETUID`、`SETGID`、`KILL` | 技能自带的只读操作（默认开启）由 Edge 内置的原生客户端在 Edge 进程里执行，不需要这三项。只有要用脚本类技能工具时，才把环境变量 `PICUS_EDGE_ALLOW_SKILL_SCRIPTS` 设为 `"true"`，并在 `capabilities.add` 里加上这三项（脚本以 `nobody` 身份执行，超时后结束它的进程组）；不加时脚本类工具返回「无法以独立用户执行」 |
| 以 root 运行 | 读容器运行时的套接字，以及上面这些 |
| 不开 `privileged`，禁止提权，其余能力全部去掉，根文件系统只读，seccomp 用 RuntimeDefault | 收窄攻击面，不改变上面说的等同 root 的事实 |
| hostPath `/var/lib/picus-edge-k8s`（可写） | 各节点保存自己的设备凭据（0600），Pod 重建后不用重新注册 |
| hostPath `/etc/os-release`（只读） | 报告节点自己的操作系统，而不是镜像的 |
| tolerations `Exists` | 控制面节点、有污点的节点也安装 |
| 命名空间带 `pod-security.kubernetes.io/enforce: privileged` | 上面几项会被 Pod Security 的 baseline 和 restricted 级别拒绝 |

这三项是否都需要，在一台跑着 80 个进程的 Linux 机器上实测过（root、宿主进程命名空间、去掉全部能力后逐项加回）：两项能力都不给时只能读到 1 个进程的套接字归属；只给 `SYS_PTRACE` 是 33 个（只有 root 的进程）；只给 `DAC_READ_SEARCH` 是 1 个；两项都给才是全部。所以都保留。

## 开启容器采集（可选）

在 `container_socket` 填节点上容器运行时的套接字路径，例如 `/run/containerd/containerd.sock`。填了才采集容器，清单会：

- 设置 `PICUS_EDGE_COLLECT_CONTAINERS=true` 与 `PICUS_EDGE_CONTAINER_SOCKET`；
- 把套接字所在目录只读挂进同一路径（挂目录而不是文件，运行时重启后套接字换了也能连上）。套接字直接放在 `/run` 或 `/var/run` 下时（如 `/var/run/docker.sock`）只挂这一个套接字文件，免得把节点上其它套接字一并带进来；这种情况下运行时重启后要重建 Edge 的 Pod。

含义：挂进来的是套接字所在目录时，目录里的其它套接字也能被连接（只读挂载不限制连接套接字），这等于让 Edge 能访问该节点的容器运行时。套接字不能直接放在根目录下。

## 主机版 Edge 开启容器采集

默认不采集。安装时加 `--collect-containers`，可选 `--container-socket <路径>`；不指定路径时依次找 `/var/run/docker.sock`、`/run/podman/podman.sock`、`/run/containerd/containerd.sock`、`/run/k3s/containerd/containerd.sock`、`/run/crio/crio.sock`，用第一个存在的：

```bash
curl -fsSL <平台地址>/api/v1/devices/edge/install.sh | sudo sh -s -- --server <平台地址> --token <一次性令牌> --collect-containers
```

脚本把套接字的属组写进 systemd 单元的 `SupplementaryGroups`，Edge 以 `picus-edge` 用户经这个组连接套接字。套接字只对 root 组开放时（多见于 containerd、CRI-O）脚本会停下：先把套接字交给一个专用的组再装。含义：能用这个套接字的进程通常等同于拥有该运行时的全部权限（Docker 即等同 root）。要关闭，不带 `--collect-containers` 重新运行安装脚本。

## 凭据放在哪里

- 注册令牌：Kubernetes Secret `picus-edge-enroll`，清单只引用它（`optional`），不写进清单正文。
- 设备凭据：各节点的 `/var/lib/picus-edge-k8s`，权限 0600，只有该节点的 Edge 持有。
- 平台只存令牌和设备凭据的哈希。

## 新增节点

新节点加入集群后，DaemonSet 会自动在上面起 Pod。若 Secret 已删除、令牌已撤销、过期或次数已用完，先在控制台重新生成令牌（会作废上一个），再更新 Secret：

```bash
kubectl -n picus-edge create secret generic picus-edge-enroll --from-file=token=/dev/stdin --dry-run=client -o yaml | kubectl apply -f -
kubectl -n picus-edge rollout restart daemonset/picus-edge
```

已经注册过的节点凭据在本地，不受影响。

## 升级

平台升级后，现有 DaemonSet 继续使用已部署的 Edge。需要升级 Edge 时，离线环境先按 [离线安装](#离线安装导入-edge-镜像) 推送或导入目标版本的镜像，再把 DaemonSet 中 `edge` 容器的镜像换成实际的引用：推到内网仓库时用 `registry.example.com/picus/picus-edge:<Edge 版本>`（可固定多架构索引摘要），直接导入节点时用 `docker.io/picus/picus-edge:<Edge 版本>`。

```bash
kubectl -n picus-edge set image daemonset/picus-edge edge='<镜像引用>'
kubectl -n picus-edge rollout status daemonset/picus-edge
```

也可以先更新平台的 `edge.image`、执行 `sudo sh /opt/picus/install.sh apply`，再下载新清单，核对镜像后 `kubectl apply -f picus-edge.yaml`。节点的 hostPath 状态目录 `/var/lib/picus-edge-k8s` 保留设备凭据，Pod 重建后沿用；清单以 `maxUnavailable: 1` 控制滚动更新。主机版流程见 [Edge 升级](部署.md#edge-升级)。

## 卸载

1. 删除工作负载：`kubectl delete -f picus-edge.yaml`，或直接 `kubectl delete namespace picus-edge`（连同 Secret 一起删）。清单里只有命名空间 `picus-edge`、ServiceAccount 和 DaemonSet，没有集群级的对象，删掉命名空间就不剩别的。
2. 每个节点上只删除 `/var/lib/picus-edge-k8s`，设备凭据随之清除。**不要删 `/var/lib/picus-edge`**，那是主机版 Edge 的目录（主机版用安装脚本卸载，见 [Edge 卸载](部署.md#edge-卸载)）。
3. 在控制台的主机页点「移除设备」，平台侧的凭据立即作废。
4. 在控制台「注册令牌」里撤销还没用完的令牌；Secret 在别的命名空间或单独保留时一并删除：`kubectl -n picus-edge delete secret picus-edge-enroll`。

## 设备在平台上被移除之后

Edge 的凭据随设备一起作废。Pod 里的 Edge 报「设备已在平台上移除，凭据已作废，需要重新注册」并以退出码 3 退出，Pod 进入 `CrashLoopBackOff`。这是有意的：设备是管理员移除的，Edge 不会自己拿 Secret 里的令牌重新注册。要让这个节点重新接入：

1. 删掉该节点上的 `/var/lib/picus-edge-k8s`；
2. 在控制台生成新令牌并更新 Secret（见「新增节点」的两条命令）；
3. `kubectl -n picus-edge rollout restart daemonset/picus-edge`。

节点会以一台新设备接入。只想停用时，删除 DaemonSet 即可：设备在最后一帧 45 秒后显示离线（心跳每 15 秒一次，所以是 Pod 停掉后 30 到 45 秒）；Pod 停掉时隧道随之关闭，关闭后 45 秒内没有重连，主机详情的「最近变更」里记一条「Edge 离线」，时间是最后一帧。节点直接断电、隧道没有正常关闭时，平台要先等 45 秒读超时，这条记录最晚在 90 秒左右出现。实测：删除 DaemonSet 后约 30 秒显示离线，约 47 秒出现记录。

## 实测记录

在下面的环境里按本文的步骤装过、拆过一遍，对照记录与截图在 [验收/Kubernetes实测](验收/Kubernetes实测/)：

| 项 | 值 |
|---|---|
| 集群 | Docker Desktop 4.99.0 自带的 Kubernetes，kind 模式，单节点 `desktop-control-plane` |
| 版本 | Kubernetes v1.36.1，containerd 2.3.1，节点系统 Debian 13，内核 6.6.87.2（WSL2） |
| 平台 | 本机 compose 环境，`server.public_url: http://host.docker.internal:5280` |

验证过的：

- Edge 以 DaemonSet 接入，显示为设备，操作系统是节点的 Debian 而不是镜像的 Alpine；Pod 重建后沿用节点上的凭据（`/var/lib/picus-edge-k8s/credential.json`，root 0600），不重新注册。
- 容器采集走 CRI（`/run/containerd/containerd.sock`，运行时报 `containerd`）：容器数、名称、所属 Pod 和命名空间与节点上 `crictl ps -a` 一致，pause 容器不出现；增删 Deployment、扩缩副本、Edge Pod 重建后，下一轮采集（1 分钟）跟着变。
- 清单的权限够用：只读根文件系统、去掉全部能力只加 `SYS_PTRACE` 与 `DAC_READ_SEARCH`、不挂 ServiceAccount 令牌，Edge 正常工作；Edge 不调用 Kubernetes API，不需要 RBAC。
- 设备被移除后的 `CrashLoopBackOff` 与上面的重新接入步骤；删除 DaemonSet 后设备离线。

在 Docker Desktop 的 kind 模式上试用时要知道的两点（真实集群没有这些问题）：

- 节点是 Docker Desktop 隐藏的一个容器，**不与本机 Docker 共用镜像**，也可能拉不到外网仓库。把镜像导进节点的 containerd：

  ```bash
  gunzip -c picus-edge-<Edge版本>-linux-amd64.tar.gz | docker exec -i desktop-control-plane ctr -n k8s.io images import --local -
  ```

  按节点架构选归档。版本标签可以让 Kubernetes 默认使用节点上已有的镜像。
- Pod（`hostNetwork`）用 `http://host.docker.internal:<端口>` 能连到本机发布的平台端口。控制台「Kubernetes」模块直连这个集群时，平台容器要加入 Docker 的 `kind` 网络，API 地址用 `https://desktop-control-plane:6443`（在证书的 SAN 里），CA 用 ServiceAccount 令牌 Secret 里的 `ca.crt`。

## 已知限制

- 磁盘信息是容器视角：Edge 看到的是自己容器的挂载，不是节点的全部磁盘。
- 监听端口列表有上限，超出被截断时服务页会标明「查不到不代表没在听」；只监听在回环地址的端口，抓取目标连不到。
- 只在单节点集群上验证过：多节点、令牌次数用完后的新节点、滚动升级时「同一时间最多一个节点」没有实测。
- CRI-O、k3s 自带的 containerd（`/run/k3s/containerd/containerd.sock`）、Docker 作运行时的节点、Podman 没有在真实集群上验证；主机版 Edge 在真实 systemd 主机上的安装也没有。
