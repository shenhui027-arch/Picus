# 变更提炼 API

设计见[变更沉淀成技能](变更沉淀成技能.md) §3。需登录且角色至少为 `operator`，发布需 `admin`。写接口使用 `Content-Type: application/json`。错误码前缀 `change_skill.`，完整列表见 `server/internal/changeskill/http.go` 的 `Register` 注释。

| 请求 | 参数或请求体 | 成功响应 |
|---|---|---|
| `POST /api/v1/changes/{id}/skill-drafts` | 可选 `component`（组件类型，默认取变更的组件）、`kind`（`upgrade` 或 `config_change`，默认由模型选） | `201`，草稿详情。变更须已收尾 |
| `GET /api/v1/change-skills?status=&change_id=` | `status` 可选 `draft`、`published`、`archived`；`change_id` 可选 | `200`，`{"items":[...]}`，按更新时间倒序，最多 100 条 |
| `GET /api/v1/change-skills/{id}` | — | `200`，草稿详情 |
| `PUT /api/v1/change-skills/{id}` | `{"plan": {...}}`，整份计划 | `200`，草稿详情。仅作者、仅草稿；未知字段记为校验问题，不返回 400 |
| `POST /api/v1/change-skills/{id}/publish` | `{"digest": "sha256:..."}`，审核时看到的摘要 | `200`。非作者的管理员；摘要不符返回 `409 change_skill.digest_changed` |
| `POST /api/v1/change-skills/{id}/archive` | 可选 `note` | `200`。管理员，或草稿的作者 |

## 字段

- 列表项：`id`、`skill_name`、`revision`、`title`、`component`、`status`、`executable`、`source_change_id`（来源变更清理后为 `null`）、`source_outcome`、`author`、`reviewer`、`content_digest`、`created_at`、`updated_at`、`published_at`、`archived_at`、`expires_at`（仅草稿，最近修改后 `changes.draft_retention_days` 天，默认 30）、`error_count`、`warning_count`。
- 详情另有 `plan`、`evidence`、`findings`、`files`（技能包，路径到文本）、`model`、`archive_note`，以及当前用户的 `can_edit`、`can_publish`、`can_archive`。
- `evidence` 是证据对照，每条命令记录恰好出现在一处：
  - `steps[]`：候选步骤，`index`、`kind`（`check`、`write`、`manual`）、`class`、`evidence`（`version`、`health`、`config`）、`mapping` 与 `action`（规则建议的白名单动作）、`cwd`、`command`（已遮蔽）、`exit_code`、`ref`、`repeats[]`、`reasons[]`、`needs_review`。
  - `folded[]`（`reason`：`browse`、`cwd`、`observe`、`repeat`）、`side[]`（`reason`：`failed-attempt`、`temp-file`、`exploration`，失败尝试带 `retried_by`）、`gaps[]`（`gap` 同变更记录的缺口原因）。
  - `ref` 指向原始记录：`event_id`、`window_id`、`session_id`、`device_id`、`seq`、`started_at`、`offset_ms`（会话内偏移，回放从这里开始）。回放仍走 `GET /api/v1/terminal/sessions/{id}/recording` 的原有授权。
- `plan.steps[]`：`id`、`phase`（`precheck`、`version_check`、`change`、`verify`）、`role`、`title`、`action`、`params`、`probes`、`manual`、`evidence`（事件 ID）、`depends_on`、`executable`。`plan.rollback[]` 按执行顺序列出每个变更步骤的撤销方式。
- `findings[]`：`rule`、`level`（`error` 让草稿不可执行，`warning` 只提示）、`step`、`field`、`message`。界面按 `rule` 翻译（`changeSkills:rule.*`）。

## 技能库

已发布的版本装进用户技能目录。`GET /api/v1/skills` 的条目多一个 `change_revision`（来源版本 ID），非零即显示「来自变更」并链接到 `/api/v1/change-skills/{id}`。目录里的副本只供阅读，执行（PR 3）只认数据库里按摘要定版的内容。
