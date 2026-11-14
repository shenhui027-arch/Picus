# 代码仓库检索验收截图

2026-11-14，独立 compose 环境（项目名 `coderepo`），两个来源：公开 HTTPS 仓库 `github.com/gorilla/mux`（只读同步），和环境内一个只读 Git 服务提供的 chi 副本 `demo-orders`（用于演示改文件后的增量）。

| 图 | 内容 |
|---|---|
| 01 | 代码仓库列表，悬停片段数：按语法树切 90、按标题切 6、按行切 5 个文件 |
| 02 | 文档检索命中带符号路径：`mux.go` 的 `Mux › handle · L428–L451` |
| 03 | 代码视图右侧的符号面板：本文件的声明，方法归在所属类型下 |
| 04 | 查 `NewRouteContext`：1 处定义（`context.go`）、15 处引用按文件分组 |
| 05 | 点一条引用跳到 `middleware/get_head.go` 第 24 行，面板保持打开 |
| 06 | 点代码里的标识符 `GetHead`，面板列出它的定义和引用 |
| 07 | 把 `NewRouteContext` 改名、删掉 `middleware/nocache.go` 并同步后：旧名字 0 处定义、0 处引用 |
| 08 | 新名字 `NewRoutingContext`：1 处定义、5 个文件里 15 处引用 |

同一环境里还经 Picus 的 MCP 端点调用了 `find_definition`、`find_references`：定义带签名与链接；`NoCache` 的定义随文件删除消失，`middleware/profiler.go` 里的 1 处使用仍按名字列出（所在函数 `Profiler`）；来源名写错时返回现有来源列表。
