# fakemcp：验收用的外部 MCP 服务替身

**这不是真实服务**，是一个带小型工单系统的 MCP 服务，用来验证 Picus 怎样列出、启用、提出并执行外部 MCP 服务的写工具。
依赖只有官方 `github.com/modelcontextprotocol/go-sdk`，其余为标准库。数据都在内存里。它不进产品镜像，也不属于 `server/` 模块。

运行：`go run . -listen :8090`（或环境变量 `FAKEMCP_LISTEN`，默认 `:8090`）；或 `docker build -t fakemcp . && docker run --rm -p 8090:8090 fakemcp`。
环境变量 `FAKEMCP_TOKEN` 不为空时，`/mcp` 要求 `Authorization: Bearer <token>`。在 Picus 的 MCP 页添加 HTTP 服务，地址填 `http://<主机>:8090/mcp`。

工具：
- `list_tickets`：声明只读，返回已创建的工单。
- `create_ticket`：不带只读声明，所以是写工具。参数 `title`（必填）、`priority`（low / medium / high）、`api_token`（可选，演示参数脱敏）。返回 `已创建工单 TKT-<n>：<title>（优先级 <p>）`。
- `fail_ticket`：写工具，总是返回错误结果。

控制接口（给验收脚本用）：
- `GET /sim/calls`：每个工具被调用的次数，以及 `create_ticket` 收到的参数列表。
- `POST /sim/schema?variant=v2`：`create_ticket` 多一个必填的 `project`；`variant=v1` 换回。
- `POST /sim/remove?tool=create_ticket`：从工具列表里拿掉这个工具；`POST /sim/restore` 恢复。

改动之后新的 `tools/list` 立刻返回新定义。
