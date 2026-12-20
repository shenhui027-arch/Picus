# 外部 MCP 写工具走审批：实测记录

环境：独立 compose 项目（Picus + PostgreSQL + `tools/fakellm` + `tools/fakemcp`），用完已清理。
`fakellm` 是按规则应答的假模型，`fakemcp` 是本地的外部 MCP 服务替身；没有连接真实模型和真实外部服务。
以下步骤保留原验收顺序。旧版截图可在 Git 历史中查阅。

| 步骤 | 内容 |
|---|---|
| 01 | 管理员在 MCP 页启用写工具 `create_ticket`，启用前确认 |
| 02 | 写工具已启用，行内标注「需审批」 |
| 03 | 账号 lina 在对话里让智能体建工单：只生成审批单 #1，此时 `fakemcp` 的调用次数为 0 |
| 04 | 发起人 lina 打开审批单：注明「该用户不能自己批准」；直接调批准接口返回 403 `actions.self_approval` |
| 05 | 另一位成员 chen 的待审批列表 |
| 06 | 审批抽屉：外部服务名、工具名与描述、完整参数（`api_token` 显示为 `***`）、提出时的上下文、来源对话 |
| 07 | 批准前再次列出参数并提示无法撤销 |
| 08 | 批准后执行一次，结果记在单上；`fakemcp` 收到的是原始参数，`create_ticket` 调用次数为 1 |
| 09 | 结果作为一条消息回到发起的对话（上方是 #2 未执行的说明，下方是 #3 执行成功） |
| 10 | 审批单 #2：提出后把 `create_ticket` 的参数结构换成另一版再批准，平台没有调用（`tool_changed`），`fakemcp` 调用次数不变 |

审计（#1）：`lina action.request` → `chen action.approve` → `system action.dispatch` → `system action.result` → `system assistant.notice`。
