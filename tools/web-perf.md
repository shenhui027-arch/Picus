# 控制台性能与截图回归

使用本机隔离演练站点，预先创建可读的事件、调查证据、报告及版本。测试账号通过进程环境变量 `PICUS_LAB_USERNAME` 和 `PICUS_LAB_PASSWORD` 传入。不要把密码写入参数、测试数据或截图。

## Windows 演练资源预检

在 Docker Desktop 上运行整栈门禁或离线构建前，先执行 `python tools/lab-preflight.py`。检测到 VMware 虚拟机进程、Docker Desktop 的 WSL 发行版未运行或 Docker 上下文未指向本机 Desktop 时，脚本会退出并返回非零。WSL 可用内存低于 3 GiB，或已配置交换空间且剩余不足 1 GiB 时，也会返回非零。阈值仅用于本机演练调度。

用 `python tools/lab-preflight.py --inventory` 查看哪些组占用内存。脚本只采一次 `docker stats --no-stream`，按组汇总容器数和内存用量，取 `MemUsage` 斜线左侧的读数并换算为 MiB。样本缺失时会标明缺失并返回非零。资源不足时仍会先显示清单，再返回非零。两种模式都只读，不会启停、删除容器或调整资源。

分组依据是运行中容器的名称。以 `picus-` 开头、以 `-preview` 或 `-app` 结尾的计为预览应用。脚本按名称中的版本标记（如 `rc11`、`rc.12` 或 `v0.1.0`）区分应用和配套资源，多个已知版本的应用同时运行时会提示。未标版本的应用和数据库单独汇总，其余未标版本的 Picus 容器和 Picus 专用 BuildKit 构建器归入共享基础设施。其他项目仅展示合计。版本标记未与镜像或应用的实际版本核对。

## 千项服务基线

将 `tools/web-perf-services.py` 放进演练 Prometheus 所在的隔离容器网络。用 Python 3.10 或更新版本运行，容器内监听 8100，无需向宿主机映射端口。以服务名 `picus-perf-exporter` 为例，在演练 Prometheus 的 `scrape_configs` 中追加以下配置。

```yaml
- job_name: picus-perf
  scrape_interval: 10s
  static_configs:
    - targets: ['picus-perf-exporter:8100']
```

等至少三个抓取周期，检查 `count(traces_spanmetrics_calls_total{job="picus-perf"})` 为 2000。样本由 payments、orders 各 500 个同名服务组成，包含空闲、异常、延时上报和只有客户端记录的情况。采集器只提供计数序列。拓扑测试另需确认演练站点已发现或预置相应的服务节点，避免误用空图。演练数据不能混入实际业务。

## 复测

只排查服务首屏时，使用 `--service-focus` 交替测量拓扑、一小时服务清单和六小时服务清单。下例沿用千服务下限，针对三个入口分别判定预算。

```sh
python tools/web-perf.py --base http://127.0.0.1:15688 \
  --compare http://127.0.0.1:15698 --service-focus --rounds 5 --min-services 1000 \
  --max-js-kib 640 --max-data-ms 2500 --out .evaltmp/perf/services.json
```

服务首屏以首个可点击的服务详情链接进入视口为准。每个样本的 `requests` 记录点击前发起且采样时已完成的关键请求。`metrics` 表示服务指标，`identities` 表示当前页的资产链接查询。比较版本时同时检查首轮和后续轮次，禁用浏览器缓存不会清除服务端的历史发现缓存。

### 六小时历史验收

需要快速重放时，先在隔离环境生成历史，再用同一版本的 promtool 导入全新数据目录。以下命令在 Bash 执行。请为中间文件预留约 400 MiB，并确保目标目录没有运行中的 Prometheus。

```sh
python tools/web-perf-services.py --history > history.om
promtool tsdb create-blocks-from openmetrics history.om ./replay-data
```

用 `--replay` 启动上述采集器，再用 `--storage.tsdb.path=./replay-data` 启动演练 Prometheus，保持 job 和目标地址与示例完全相同。历史每 30 秒一个样本，覆盖 6 小时 15 分钟。实时抓取延续相同计数器，导入耗时过长时须检查衔接处是否有空桶。不要将回放写入现有业务目录。

`fixtures[].dense` 只核验服务清单和拓扑规模。仅抓取三个周期可做首屏冒烟测试，无法证明六小时内持续有千项服务。要检查历史覆盖率，给上面的命令追加 `--history-prometheus http://127.0.0.1:19090`，端口换成被测站点共用的独立演练 Prometheus。仅支持本机回环 HTTP，查询不携带站点登录信息，不跟随重定向。省略该参数时保留原流程，结果中没有 `history` 即表示历史未核验。

脚本以计时开始前最近的整五分钟为结束时间，计时后通过 `/api/v1/query_range` 检查此前六小时。每桶取左开右闭的五分钟，要求服务至少有一条 `traces_spanmetrics_calls_total` 序列在桶内有两个样本。按命名空间、服务名和部署环境去重，排除空服务名，计数不增长的服务也计入。准备数据时应为边界对齐和延迟上报预留时间，建议覆盖六小时十分钟。

结果的 `history` 保存查询地址、PromQL、起止 Unix 秒、步长、服务下限和各桶结束时间及服务数。复查时从 `start + step_seconds` 查询至 `end`。`covered_buckets` 表示达到下限的桶数，缺样本的桶显示 `null`。只有 72 桶均达到 `--min-services` 才通过。查询失败、返回警告或数据格式异常也会记录失败并以非零码退出。该检查只证明指定数据源的逐桶规模，无法核对站点的数据源配置或确认每桶服务身份完全一致。使用合成历史回放时，验收报告应注明回放方式和采样间隔，不能据此声称系统已经连续运行六小时。

### 全站复测

在已安装 Playwright 及 Chromium 的 Python 环境执行。地址、事件 ID、报告 ID 及版本按本机样本调整。两个站点应使用同一批数据和相同的账号权限。

```sh
python tools/web-perf.py --base http://127.0.0.1:15678 \
  --compare http://127.0.0.1:15688 --rounds 5 --min-services 1000 \
  --incident 5 --report 1 --version 1 --max-js-kib 640 --max-data-ms 2500 \
  --screenshots .evaltmp/perf/screens --out .evaltmp/perf/run.json
```

省略 `--compare` 可只检查一个站点。浏览器逐轮交替访问，限制为 60 毫秒延迟、10 Mbps 下行，禁用缓存。首屏时间记录业务目标首次在视口中可见的时刻。操作生效时间从导航开始计算，包含自动化等待。拓扑记录地图和关系图已完成请求的时间与压缩传输量。

性能预算只约束被验版本。规模检查要求每个站点的服务清单和拓扑服务节点数均达到指定下限，另核对被验站点的报告导航数与未筛选画廊总量。计时完成后才使用 1440 px 深色和 390 px 浅色视口保存被验版本截图。任一业务操作失败、样本不够、计数不符、预算超限、截图异常或整页横向溢出时退出码非零。截图包含演练业务数据，留在本机。跨版本视觉复审时对旧版单独执行一次，使用不同的输出目录。

### 慢访问检查

每个版本和页面分别记录首屏的中位数、P95 和最慢耗时。可选参数 `--max-p95-data-ms 2500 --max-peak-data-ms 2500` 分别约束后两项，原有 `--max-data-ms` 仍只限制中位数。P95 使用从小到大排序后第 ⌈0.95 × 成功次数⌉ 个实测值，少于 20 次时等于最大值。建议每个入口至少测 20 轮。失败样本单独保留并使检查失败。
