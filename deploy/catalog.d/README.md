# catalog.d：现场补充目录

Picus 把会随生态增长的产品知识做成内置目录，打包在程序里：组件识别、指标口径、SNMP 厂商档案、主机检查阈值、调查常驻工具、告警融合规则、脱敏规则等。现场需要补充或调整时，在这里放 YAML 文件，**不要写进 application.yaml**（它只放数据库、监听、数据源、认证、算法权重这类通用配置）。

## 目录

| 子目录 | 内容 | 合并键 | 合并方式与不能做的操作 |
|---|---|---|---|
| `components/` | 拓扑组件识别：新组件族，或给已有族、角色追加进程名、镜像、端口 | `family`，角色按 `role` | `traits`、`aliases`、`match`、`ports`、`samples`、`roles`、`skills` 只追加。已有角色可改显示名、追加匹配和端口，不能改 `required_port`。`metrics` 按 ID 整条替换，已有族的 `kind`、`protocol_family` 固定，`relations` 只在内置目录定义。 |
| `metric-dialects/` | 指标口径：指标名前缀 `metric_prefix`、追加指标、覆盖单项查询、新增口径。现场写的指标含义 `meaning` 在界面上原样显示，不随界面语言翻译 | `dialect`，能力按 `id` | 已有口径可覆盖 `metric_prefix`，追加不重名的 `series`，按已有能力 ID 覆盖 `query` 或 `requires`。已有口径和能力的其他字段固定。 |
| `service-scope/` | 服务作用域：区分同名服务用的 namespace、部署环境的 Prometheus 标签名（`labels`）和调用链资源属性名（`attributes`），按顺序取第一个有值的；列表只追加 | 无（单项） | 只追加，服务器文件或内置里已有的标签名、属性名删不掉；整个目录只有一项（界面层文件 `ui/_scope.yaml`）。 |
| `snmp-profiles/` | SNMP 厂商档案：新增档案，或覆盖某张表的 OID | `name` | `match` 和 `samples` 只追加，`device.subtypes` 按子类合并且关键词只追加，`tables` 按表、列、枚举键合并。下层已停用的表不能重新启用，通用档案不能设置父档案或匹配条件。 |
| `host-checks/` | 主机检查：可调阈值、改级别、停用。停用或放宽安全类、恶意软件类检查后，入侵、挖矿、后门这类问题可能漏报 | `id` | 管理员可覆盖允许调整的 `enabled`、`level`、已有参数值和定级阶梯。检查类别、类型、来源、适用条件、耗时、覆盖来源、参数范围和属性固定。由告警覆盖的检查须到告警规则里调整。 |
| `os-eol/` | 操作系统停止支持日期 | `platform`（不区分大小写） | `aliases` 只追加，不能挪用其他平台的别名。`releases` 按版本前缀合并并覆盖已有值。 |
| `toolsets/` | 调查时常驻的工具 | `id` | `resident`、`on_demand`、`match.object_kinds`、`match.has_labels` 只追加，`match.labels` 按标签名合并、同名值可覆盖。 |
| `fusion/` | 告警融合：哪些规则名算主机本身的故障（`host_rules`），哪些标签说明同属一组（`peer_labels`）、只加少量分（`shared_labels`）；列表只追加 | `name` | `host_rules`、`peer_labels`、`shared_labels` 只追加，不能删除下层已有项。 |
| `anomaly-profiles/` | 异常检测参数：延迟、错误率、饱和度、积压四类各一份，基线窗口与分位数、和上周同时段比、持续时长、倍数、绝对下限、新常态截止；告警规则和调查里的检测器共用 | `category` | 已有类别的 `category`、`onset_kind` 固定，`exclude_metrics` 只追加，其余按项覆盖。 |
| `anomaly-rules/` | 异常检测规则：按运行形态写的信号（PromQL、保留的对象标签、流量守卫），生成 Prometheus 记录规则与告警规则，随告警规则一起下发 | `name` | 已有规则的 `signal`、`category`、`form`、`family`、`source`、`volume.expr` 固定；可改启停、级别、文案、`weekly`、`volume.min` 和 `detect` 的单项。0/1 状态和有物理上限的指标会被拒绝。 |
| `skill-ops/` | 技能操作：各组件的只读操作和按版本区间的写法（变体）。可以给已有操作加变体（例如适配现场的特殊版本），或新增操作；每个变体加载时都要过和 Edge 一样的只读策略（SQL 过解析器、只查系统库，Redis 只用诊断命令，HTTP 只 GET 白名单前缀），不合规的报出文件名和字段 | `id`（`<组件>.<操作>`） | 同 `id` 时现场的 `variants` 排在内置变体前面（先被选中），给了的标量字段覆盖，`params` 整组替换；`disable: true` 停用内置操作。`component` 固定。 |
| `change-skill/` | 变更提炼：命令归类（去噪）、各组件的版本检查、写操作到白名单动作的映射和处置计划（`common` 为通用去噪规则，其余按组件类型）。映射可以指向动作目录还没有的动作，用到它的步骤判为不可执行；不能借此放开任意命令或脚本 | `name` | `commands`、`units`、`packages`、`config_roots`、`install_roots` 只追加；`versions`、`checks` 按 `id`，`actions` 按 `name`，`plans` 按 `kind` 整条替换；`common` 只能补 `wrappers`、`temp_paths`、`commands`。`name` 固定。 |
| `redaction/` | 脱敏规则：追加或覆盖自己的正则，停用个别（`disable`）或全部（`builtin: false`）内置规则。**停用后口令、令牌、密钥可能以明文进入模型上下文和调查存档** | 正则按 `name`，设置用 `_settings` | 管理员可用 `builtin` 覆盖内置规则总开关。`disable` 各层累加，界面层不能重新启用下层停用的规则。同名现场正则连同样例整条替换。 |
| `notification-policies/` | 通知策略：告警发到哪些通知渠道、多久提醒一次、哪些时段才发；一棵树，和 Alertmanager 的 route 对应。Picus 据此生成 alertmanager.yml | `name` | 同名整项替换。根节点 `default` 不能删，`name`、`parent` 固定；导入写入的 `passthrough` 固定。 |
| `alert-rules/` | 自定义告警规则：Picus 写进 Prometheus 的规则目录并触发重载 | `name` | 同名后加载者覆盖写出的字段，`labels` 整组替换，`name` 固定。最多 500 条。 |
| `inhibit-rules/` | 抑制规则：某类告警触发时，同一主机等范围内的另一类告警不再通知 | `name` | 同名整项替换。 |
| `time-intervals/` | 静默时段：通知策略引用的生效或静音时段 | `name` | 同名整项替换。被通知策略引用的时段不能去掉。 |

每个子目录里的示例文件内容都是注释，不会生效；照着改、去掉注释即可。

`components/` 可用 `tier` 指定组件图层级（`access`、`app`、`middleware`、`data`、`observability`），用 `abbr` 指定两字母缩写。省略 `tier` 的中间件族归中间件层。
`cluster` 声明单元归并的证据和形态。没有匹配证据的实例各自成单元。

- `replication` 按同族实例间的复制关系归并。
- `membership` 按同族实例共同所属的集群节点归并。
- `peer_port` 按连到同族实例目录中标为 `use: peer` 的端口的连接归并。
- `monitors:<family>` 按 `monitors` 关系归入目标族的单元。例如 `"monitors:redis"` 让哨兵归入其监控的 Redis 单元，沿用该单元的族名。关联多个目标单元或形成监控环时，各单元保持独立。
- `split` 将已归并且包含至少两种目录角色的单元标为 `split`。复制证据优先，满足复制关系的单元标为 `primary_replica`。

`tier`、`abbr` 和 `cluster` 与 `icon` 一样由现场非空值覆盖，其中 `cluster` 整组替换。

## 规则

目录里请勿保存凭据。版本库会脱敏 YAML 副本，并将脱敏规则样例的输入和期望值替换成 `[REDACTED]`。

- 平台读类别顶层和 `ui/` 下的 `.yaml`、`.yml` 文件，跳过以 `.` 开头的文件和更深的子目录。
- 一个文件可以写一项（映射），也可以写多项（列表）；格式和内置目录相同，字段写错或拼错会报错。
- 先加载内置条目，再按文件名排序加载各类别的顶层文件，最后加载该类别的 `ui/`。具体字段如何覆盖或追加，沿用各类别的合并规则。建议用 `10-xxx.yaml`、`20-xxx.yaml` 这样的前缀控制顶层文件的顺序。
- 升级不会覆盖这里已有的文件（只更新 README.md），新版本带来的示例只在文件不存在时放进来。

各类别的 `ui/` 由界面写入，每个条目一个 YAML 映射。请在界面编辑；手动修改也会在扫描时记入版本。若删除了界面层文件，且数据库最新的界面层版本仍有内容，平台启动或在界面重新读取时会重建文件。要去掉界面修改，请在界面选择「恢复默认」。

## 生效

```sh
sh install.sh catalog-check   # 只校验，出错时报出文件名和字段路径
sh install.sh apply           # 校验通过后重启平台生效
```

平台启动时也会校验，任何一处错误都会让平台拒绝启动并在日志里报出文件名和字段路径。

有些写法合法但可能不是本意（例如主机检查的上报门槛低于定级阶梯的最低档，介于两者之间的上报会被丢弃；又如新增的主机指标口径没写 `scrape` 和 `use: rca` 的查询，就不参与 RCA 的主机资源分析，没写 `inventory` 就不参与设备绑定），这类只报警告：校验照样通过、平台照常启动，警告同样带文件名和字段路径，启动时记在日志里。
