# 变更记录 API

需登录且角色至少为 `operator`。写接口使用 `Content-Type: application/json`。终端申请继续要求同源请求。

| 请求 | 参数或请求体 | 成功响应 |
|---|---|---|
| `POST /api/v1/changes` | `title` 必填。可选 `component`、`from_version`、`to_version`，均为字符串 | `201`，一条打开中的记录 |
| `GET /api/v1/changes?status=open` | `status` 可选，取 `open` 或 `closed` | `200`，`{"items":[...]}`，按创建时间倒序，最多 50 条 |
| `GET /api/v1/changes/{id}` | 正整数记录 ID | `200`，记录字段加 `windows` 和 `events`，无数据时返回空数组 |
| `POST /api/v1/changes/{id}/close` | `outcome` 必填，取 `success`、`failed` 或 `partial`。可选字符串 `note` | `200`，收尾后的记录。仅创建者或管理员可操作 |

## 返回字段

- 记录包含 `id`、`title`、`component`、`from_version`、`to_version`、`created_by`、`created_at`、`status` 和 `note`。收尾后另有 `outcome`、`closed_by` 和 `closed_at`。人员字段返回显示名。时间为 RFC 3339。
- `window_count` 是关联窗口数，`host_count` 是这些窗口的去重设备数。另有 `command_count`、`failed_count`（退出码非零的命令数）和 `gap_count`。
- `windows[]` 包含 `window_id`、`device_id`、`device_name`、`requester`、`starts_at` 和 `sessions`（会话 ID 数组）。
- `events[]` 按 `started_at`、`session_id`、`seq` 升序。每项有 `id`、`window_id`、`session_id`、`device_id`、`device_name`、`seq`、`kind` 和 `started_at`。`command` 事件可带 `command`、`cwd`（结束时目录）、`ended_at` 和 `exit_code`。文本经过遮蔽和截断。退出码 0 代表成功。
- `gap` 事件的原因见 `gap` 字段。`hook_unavailable` 表示未收到有效钩子序列，`capture_limit` 表示达到会话采集上限，`disconnected` 表示会话结束前未收到命令结束序列，可能保留已遮蔽的命令，缺少结束时间和退出码。`write_failed` 表示一批采集事件在重试后仍未写入，`flush_timeout` 表示会话收尾等待超时，仍有采集事件未写入。这两种缺口的 `seq` 是丢失范围的起始序号，`started_at` 和 `ended_at` 标记丢失的时间范围。

## 关联终端申请

`POST /api/v1/terminal/requests` 接受可选的正整数 `change_id`。省略或传 `null` 时使用普通终端申请。申请仍需审批。已有记录须处于 `open`，申请成功后响应的 `params.change_id` 为字符串。审批建窗前若变更已关闭或清理，审批返回 `409 actions.change_unavailable`。

结构化采集适用于普通 Bash 会话。独立 root 终端、非 Bash 和未装钩子的旧 Edge 会话保留原有回放，并记录 `hook_unavailable`。

无效编号、状态或结果返回 `400`，不存在的记录返回 `404 change.not_found`，已关闭的记录返回 `409 change.closed`，越权收尾返回 `403 change.close_forbidden`。记录的查看、新建、收尾及终端申请关联均写入审计。
