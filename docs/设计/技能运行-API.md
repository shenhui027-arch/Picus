# 技能运行 API

设计见[变更沉淀成技能](变更沉淀成技能.md) §4、§5。需登录且角色至少为 `operator`。写接口使用 `Content-Type: application/json`。错误码前缀 `change_run.`，完整列表见 `server/internal/changerun/http.go` 的 `Register` 注释。

| 请求 | 参数或请求体 | 成功响应 |
|---|---|---|
| `GET /api/v1/change-skills/{id}/run-options` | — | `200`，发起表单数据：版本对、角色（最少节点数、顺序）、参数声明、每台设备能否绑定及原因、各环境的整组审批资格 |
| `POST /api/v1/change-skills/{id}/runs` | `digest`（看到的内容摘要）、`from_version`、`to_version`、`bindings`（角色 → 设备 ID 列表，按执行顺序）、`params`、`environment`、`note` | `201`，运行详情，状态 `prechecking`。前提全部通过才变为 `ready`，任何一台不满足则 `precheck_failed`，所有主机均无写入 |
| `GET /api/v1/change-runs?status=&revision_id=` | 均可选 | `200`，`{"items":[...]}`，最新在前 |
| `GET /api/v1/change-runs/{id}` | — | `200`，运行详情 |
| `POST /api/v1/change-runs/{id}/precheck` | — | 重新检查前提 |
| `POST /api/v1/change-runs/{id}/resume` | — | `ready` 开始执行；`paused` 用新尝试继续（审批被拒、过期、撤回、Edge 写前拒绝、终端占用） |
| `POST /api/v1/change-runs/{id}/group-approval` | — | 申请整组审批。仅发起人；同一受审范围 3 次有效成功后才可用，只覆盖无审批类别的写步骤 |
| `POST /api/v1/change-runs/{id}/cancel` | 可选 `note` | 取消，撤回未处理的审批单 |
| `POST /api/v1/change-runs/{id}/rollback` | 可选 `note` | 生成回滚计划，状态 `rolling_back`，每个回滚步骤逐台单独审批 |
| `POST /api/v1/change-runs/{id}/steps/{step}/retry` | — | 失败步骤在该主机重新检查通过后另起一次尝试 |
| `POST /api/v1/change-runs/{id}/steps/{step}/resolve` | `outcome`（`succeeded`、`failed`、`not_run` 或空字符串）、`note` | 核对结果未知的步骤。发起人不能核对。空 `outcome` 仅在重新查询 Edge 账本确认 `refused` 时生效，此时 `note` 可省略。与账本矛盾返回 `409 change_run.resolution`。 |
| `GET /api/v1/change-runs/{id}/steps/{step}/op` | — | 实时查询该步骤在 Edge 账本里的记录（`status`：`succeeded`、`failed`、`refused`、`in_progress`、`unknown`、`not_seen`） |

步骤的批准不在这里：走审批中心 `POST /api/v1/approvals/{id}/approve`，只能在控制台，发起人不能批准自己的运行，全局自批开关对技能运行无效。

配置写入需要审核人在发布前通过 `PUT /api/v1/change-skills/{id}` 提交更新后的 `plan`。在 `plan.config_edits` 中，以 `config.apply` 的步骤 ID 为键填写相对文件路径 `file`、解析格式 `format` 和包含字段名、字符串值的 JSON 对象文本 `fields`。这三项进入发布内容摘要，运行时只从目标主机绑定基线摘要和备份编号。

## 字段

- 运行：`id`、`revision_id`、`skill_name`、`revision`、`content_digest`、`component`、`from_version`、`to_version`、`environment`、`params`、`mode`（`stepwise`、`group`）、`status`、`reason`、`requested_by`、`expires_at`、`plan`（冻结计划：`roles[]`、`observe_seconds`、`steps[]`、`rollback[]`）、`plan_digest`、`precheck[]`（每台主机 `ok`、`reasons[]`、`result`）、`steps[]`、`group_request_id`、`eligibility`（`successes`、`threshold`、`eligible`、`last_reset`），以及当前用户的 `can_start`、`can_cancel`、`can_rollback`、`can_request_group`。
- 步骤：`id`、`seq`、`direction`（`forward`、`rollback`）、`attempt`、`plan_step`、`role`、`device_id`、`device_name`、`phase`（`precheck`、`version_check`、`change`、`verify`、`observe`）、`action`、`params`、`approval`（`per_step`、`groupable`、`none`）、`request_id`（审批单）、`op_id`、`status`、`reason`、`pre`、`post`、`receipt`（Edge 执行收据，含 `before`、`after`、`backup`、`package`）、`backup`（恢复点及 `expires_at`）、`already_at`、`resolved_by`、`resolution`。
- 审批单：技能运行的审批单 `source` 为 `change_run`，多一个 `change` 字段：`run_id`、`step_id`、`skill_name`、`revision`、`content_digest`、`role`、`seq`、`direction`、`attempt`、`from_version`、`to_version`、`classes`（`root`、`restart`、`config`、`package`）、`precheck`（该主机的前提结果：版本、安装包摘要与事务影响、安装脚本、配置摘要）、`rollback`、`group[]`（整组审批覆盖的步骤）。整组审批单的 `action` 为 `change.group`，`device_id` 为 0。

## 保留期

`application.yaml` 的 `changes.audit_retention_days`（默认 365，不得低于 365）决定运行、步骤、审批单和审计保留多久；`changes.backup_retention_days`（默认 7）随每个步骤下发给 Edge，恢复点按自身收据里的到期时间在主机上清理。
