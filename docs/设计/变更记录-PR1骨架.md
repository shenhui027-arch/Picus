# 变更记录 PR 1 骨架（能记录和标注）

设计见[变更沉淀成技能](变更沉淀成技能.md)。本文件是编排者给出的实现骨架：类型、表结构、接口签名、路由已经定好，实现者只填 `TODO(codex)` 的函数体和下面列出的接入点，不新增别的东西。

## 本 PR 只做这些

1. 变更记录：新建、列表、详情（时间线）、收尾标注（成功 / 失败 / 部分 + 说明）。
2. 终端申请可关联一条打开中的变更（`POST /api/v1/terminal/requests` 增加可选 `change_id`）。
3. 关联了变更的窗口，其会话启动 bash 时装上 shell 集成钩子；平台从会话已收到的输出流里解析命令事件（命令、cwd、起止时间、退出码），遮蔽后写入 `change_events`。
4. 缺口：无钩子（非 bash、旧 Edge）、超出每会话事件上限、断连时命令未结束，都作为 `gap` 事件写入。
5. 保留期：关闭超过 `changes.retention_days`（默认 90）的记录连同事件删除，挂在现有终端清理任务里。
6. 审计：`change.create`、`change.view`、`change.close`、终端申请关联变更时在现有终端审计里带上 `change_id`。

## 本 PR 明确不做

- 配置文件 diff、版本识别（留给 PR 1b，另给骨架）。
- AI 提炼、技能草稿、执行计划、审批执行（PR 2、PR 3）。
- 前端界面（另由前端实现）。
- 新的 Edge 消息类型、新的调度器、新的第三方依赖。
- 修改录像格式或回放逻辑；钩子输出的 OSC 序列原样留在录像里（xterm.js 忽略）。
- 变更成员、权限分级、事件修订历史、时钟偏差校正字段。

## 文件与接入点（只允许改这些）

| 文件 | 内容 |
|---|---|
| `server/internal/store/migrations/20261126100000_change_records.sql` | 已写好，不要改结构 |
| `server/internal/changes/changes.go` | 填 `Create`、`List`、`Get`、`CloseRecord`、`CanLink`、`Append`、`Purge` |
| `server/internal/changes/osc.go` | 填 `Parser.Feed`、`Parser.Close` |
| `server/internal/changes/http.go` | 填四个 handler，错误码前缀 `change.` |
| `server/internal/changes/*_test.go` | 新增测试 |
| `server/internal/edgeproto/terminal.go` | 已加 `TermOpen.CaptureNonce`、`TermOpened.Capture`，不要再加 |
| `server/internal/edge/` | 新增 `shellhook.go`（`//go:embed` 一个 `shellhook.bash`）与 `shellhook.bash`；在现有起 shell 的地方：`CaptureNonce` 非空且 shell 是 bash 时，用 `--rcfile` 装钩子（钩子先 source 用户原有的 `~/.bashrc`，再追加 `PROMPT_COMMAND` 与 `DEBUG` trap），`TermOpened.Capture="bash"`；否则照常启动、`Capture` 为空 |
| `server/internal/terminal/` | 申请体加 `change_id`（调 `CanLink`）；`terminal_windows.change_id` 读写；窗口关联变更时为每个会话生成随机 nonce 放进 `TermOpen.CaptureNonce`，在已有的输出处理处喂给 `changes.Parser`，批量调用 `Append`；会话结束时调 `Parser.Close`；清理任务里调 `changes.Purge` |
| `server/internal/actions/terminal.go` | `RequestTerminal` 接收可选 `change_id`，在原事务中写进现有申请 `Params`（申请审计随之带上）；审批建窗时从 `Params` 取出写入 `terminal_windows.change_id`。不新增类型字段、表列 |
| `server/internal/config/config.go` | 增加 `changes.retention_days`，默认值 90 写在现有默认值处；`deploy/config/dev/application.yaml` 有同类示例时照例补一行 |
| `server/cmd/picus/main.go` | 构造 `changes.New`、注册路由、注入到终端模块 |
| `docs/设计/变更记录-API.md` | 写清四个接口、终端申请的 `change_id`、字段含义，给前端用 |

## 约束

- 遮蔽用现有 `redact.String`，先遮蔽再截断；不另写遮蔽规则。
- 钩子兼容 bash 4.2（CentOS 7）到 5.x；base64 用 `base64 -w0`，不可用时降级为 `od` 或不上报该条并记 gap，不能让 shell 报错或卡住。钩子不得把命令写到磁盘。
- 解析器只认带本会话 nonce 的序列，单个序列超过 `MaxPending` 丢弃；不得阻塞会话输出转发（`Append` 失败只记日志）。
- 不改现有终端行为：没关联变更的窗口与今天完全一致。
- 新增代码量参考：生产代码约 800 行以内，测试另计；明显超出时先停下说明原因。

## 测试（必须有）

- `Parser`：完整序列、跨 chunk 切开、错误 nonce、畸形序列、超长、未结束命令在 `Close` 时变 `disconnected`、没有任何序列时变 `hook_unavailable`、遮蔽（用一次性测试口令验证事件里无明文）。
- `shellhook.bash`：`bash -n`；用 bash 运行一个非交互脚本样本，断言输出的序列格式（CI 环境无 bash 4.2 时注明）。
- `changes` 存储与 HTTP：创建、列表计数、详情时间线顺序、只有创建者或管理员能收尾、已关闭的变更不能再关联、事件上限触发 `capture_limit`、`Purge`。依赖数据库的用例在缺 `PICUS_TEST_DATABASE_URL` 时跳过并说明。
- 终端：申请带无效 / 已关闭 `change_id` 被拒；未关联变更的窗口不带 `CaptureNonce`。
