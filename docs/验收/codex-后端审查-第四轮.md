本轮确认 **9 个缺陷：4 个 P0、5 个 P1**，主要涉及终端启动与审批认领的时序、飞书长连接的凭据与输入边界，以及 IM 通知和巡检在并发、重启时的正确性。

1. **P0｜终端在原子认领审批之前启动 shell，撤回和并发检查发生得太晚**

   **位置：**[server/internal/terminal/session.go:181](../../server/internal/terminal/session.go:181)、[session.go:201](../../server/internal/terminal/session.go:201)、[server/internal/edge/terminal_linux.go:191](../../server/internal/edge/terminal_linux.go:191)。

   **问题：**`OpenTerminal` 已经让 Edge 启动登录 shell，服务端随后才在事务中调用 `ClaimTerminal`。认领失败后关闭 shell，无法撤销登录脚本已经造成的副作用，而且失败的这次启动没有对应的会话和录制记录。

   **触发场景：**同一申请的两个连接同时通过前置检查，两边都可能启动 shell，最终只有一个认领成功；或者前置检查之后审批被成功撤回，尚在途中的 `term.open` 仍让 shell 启动。若用户的 `.profile` 等登录脚本会写文件或启动任务，这些操作已经发生，后续拒绝不能恢复“一次审批只启动一次、撤回后不执行”的语义。

   **建议的修法：**在发送 `term.open` 前，用审批行锁原子取得独占的打开资格，使撤回、重复连接与派发有确定顺序；明确未启动时才能释放资格，启动结果不确定时不能直接恢复为可重用。现有竞态用例只断言最终保留一个会话，没有覆盖被关闭 shell 的启动副作用。

2. **P0｜飞书长连接引导请求使用 SDK 默认客户端，307／308 可以带走应用密钥**

   **位置：**[server/internal/imbot/feishu_ws.go:99](../../server/internal/imbot/feishu_ws.go:99)、[feishu_ws.go:112](../../server/internal/imbot/feishu_ws.go:112)。

   **问题：**创建 SDK 客户端时没有传入 `WithHttpClient`，模块中禁止重定向的 `f.client` 没有作用于长连接引导请求。锁定版本的 SDK 默认使用普通 `http.Client`，并把 `AppSecret` 放在引导 POST 的 JSON 正文中。[SDK 默认客户端配置](https://raw.githubusercontent.com/larksuite/oapi-sdk-go/v3.12.2/ws/client.go)、[引导请求实现](https://raw.githubusercontent.com/larksuite/oapi-sdk-go/v3.12.2/ws/client_transport.go)。

   **触发场景：**已配置的飞书地址或其反向代理对引导接口返回 `307` 或 `308`，跳转到另一主机。默认客户端会保留 POST 正文重发，目标主机因此收到完整应用密钥；认证头的跨主机处理不能保护正文里的密钥。

   **建议的修法：**通过 SDK 的 `WithHttpClient` 显式传入禁止重定向的客户端，让长连接引导请求遵守与普通平台 API 相同的凭据出口规则。

3. **P0｜飞书 SDK 的引导响应和长连接消息没有有效的内存上限**

   **位置：**[server/internal/imbot/feishu_ws.go:112](../../server/internal/imbot/feishu_ws.go:112)、[feishu_ws.go:114](../../server/internal/imbot/feishu_ws.go:114)。

   **问题：**这条接入路径没有落实普通连接器的 `connBodyLimit`：SDK 引导请求直接 `ReadAll`，WebSocket 接收路径也未设置消息大小上限；分片组装还会按上游提供的分片数量分配切片。进入 Picus 回调后的问题长度检查和并发限制都晚于这些分配。[引导响应读取](https://raw.githubusercontent.com/larksuite/oapi-sdk-go/v3.12.2/ws/client_transport.go)、[WebSocket 接收实现](https://raw.githubusercontent.com/larksuite/oapi-sdk-go/v3.12.2/ws/client_session.go)、[分片组装实现](https://raw.githubusercontent.com/larksuite/oapi-sdk-go/v3.12.2/ws/client_message.go)。

   **触发场景：**异常或被控制的飞书兼容端点在超时前返回数百 MB 的引导正文，或发送超大 WebSocket 消息。数据会先完整进入主进程内存，再进入业务处理，足以使小内存部署 OOM；时间限制不能替代字节限制。

   **建议的修法：**引导请求使用带实际读取上限的 HTTP 客户端；长连接接入必须在 SDK 解码、组包分配之前限制消息字节数、分片数及累计组包大小。只在事件回调中截短内容不能修复这一问题。

4. **P0｜新脱敏函数跳过短密钥，短密码的裸值回显仍会进入响应和日志**

   **位置：**[server/internal/telemetry/telemetry.go:70](../../server/internal/telemetry/telemetry.go:70)、[telemetry.go:86](../../server/internal/telemetry/telemetry.go:86)。

   **问题：**新加的 `redactAuth` 虽然提取了 Bearer 值和 Basic 密码，却只替换长度至少为 6 的值；数据源配置没有对应的最小长度限制。因此短密码或短令牌的裸值回显不会被清除。

   **触发场景：**Basic 密码为 `abcde`，认证网关返回 `401`，正文为 `invalid password: abcde`。完整认证头和 `username:password` 都没有出现在正文中，单独的密码又因长度不足被跳过，随后会进入 viewer 可见错误、服务日志；由智能体查询时还会进入工具结果。

   **建议的修法：**对本次调用实际使用的所有非空凭据值做替换，不按长度豁免。短凭据可能导致错误文案中更多字符被遮蔽，但不能因此保留真实密钥。

5. **P1｜群聊的 viewer 限制没有覆盖从控制台续聊产生的历史内容**

   **位置：**[server/internal/imbot/ask.go:44](../../server/internal/imbot/ask.go:44)、[ask.go:56](../../server/internal/imbot/ask.go:56)、[server/internal/assistant/ask.go:81](../../server/internal/assistant/ask.go:81)、[server/internal/assistant/chat.go:532](../../server/internal/assistant/chat.go:532)。

   **问题：**群聊只把本次调用的 `asker.Role` 降为 viewer，同一会话仍允许其拥有者在控制台以真实角色续聊。下一次群聊提问会无条件带入这些高权限回复，当前工具的角色过滤无法过滤已经保存的历史正文。

   **触发场景：**operator 在群里提问，随后打开回复中的控制台链接，在同一会话查询只有 operator 能读取的 Kubernetes Pod 日志；30 分钟内再从原群追问。该日志若已被写入控制台回复，就会作为历史内容进入群聊回答的模型上下文，并可能被复述给群成员。**高权限历史进入上下文由代码可确认，是否实际复述取决于模型。**

   **建议的修法：**为群聊会话持久化其读取角色上限，控制台续聊也沿用 viewer；需要以更高权限继续调查时，另开私人会话，避免把结果写回群聊沿用的历史。

6. **P1｜不能更新的 IM 消息被当作更新成功，后续事件通知被吞掉**

   **位置：**[server/internal/imbot/dingtalk.go:245](../../server/internal/imbot/dingtalk.go:245)、[server/internal/imbot/wecom.go:303](../../server/internal/imbot/wecom.go:303)、[server/internal/imbot/cards.go:234](../../server/internal/imbot/cards.go:234)。

   **问题：**钉钉未配置卡片模板时发送文本消息，之后的 `updateCard` 直接返回 `nil`；企业微信在更新码为空或已使用时也直接返回 `nil`。调用方据此更新数据库状态并结束投递，实际没有向用户发送任何变化。

   **触发场景：**按默认配置使用钉钉、不填 `CardTemplateID`，事件首次触发时收到文本通知；事件随后被认领、恢复，投递会命中旧消息并走空更新，用户收不到新状态，通知记录却可以显示发送成功。企业微信同一更新码被再次使用时也有相同的本地假成功路径。

   **建议的修法：**让连接器明确返回“不可更新”，由投递逻辑改为发送当前状态的新消息并替换跟踪记录；只有平台实际接受更新后，才记录为更新成功。

7. **P1｜审批卡片预占记录没有恢复路径，进程中断后会永久阻止该卡片推送**

   **位置：**[server/internal/imbot/cards.go:377](../../server/internal/imbot/cards.go:377)、[cards.go:382](../../server/internal/imbot/cards.go:382)、[cards.go:423](../../server/internal/imbot/cards.go:423)。

   **问题：**推送先独立插入 `message_ref='pending:…'` 的预占行，再调用平台；预占行没有租约或恢复处理。后续推送因唯一约束直接返回，而卡片同步又明确排除这些行。

   **触发场景：**预占 INSERT 成功后、实际发送前进程退出。重启后，这个审批单对该 IM 用户的每次推送都因冲突跳过，直到审批过期也不会收到卡片；现有清理任务也不处理此类预占行。

   **建议的修法：**给预占状态增加可恢复的期限，并在启动或同步时接管过期预占；发送状态不确定的情况应使用可核对的消息标识处理，不能无限期保留一个永不推进的占位记录。

8. **P1｜设备任务各自读取可变配置，同一轮巡检可能使用不同的检查标准**

   **位置：**[server/internal/inspections/service.go:217](../../server/internal/inspections/service.go:217)、[service.go:233](../../server/internal/inspections/service.go:233)。

   **问题：**拆分后的设备任务只保存运行和设备身份，执行时重新读取 `inspection_tasks.checks`。任务配置可以在运行期间修改，因此同一轮巡检的不同设备可能使用不同检查项或阈值，最终仍被汇总为一次完成的巡检。

   **触发场景：**一轮包含多台设备，前几台已按磁盘失败阈值 90% 完成；operator 将阈值改为 80%，后面的设备任务才开始读取配置。相同的 85% 使用率在同一轮里可能一部分正常、一部分失败；修改检查项还会使各设备结果集合不同。

   **建议的修法：**在规划该轮巡检时固定检查配置，设备任务读取该轮快照。配置修改只影响后续运行。

9. **P1｜升级前处于 running 的巡检没有迁移接续路径，旧任务会被当成成功丢弃**

   **位置：**[server/internal/inspections/service.go:194](../../server/internal/inspections/service.go:194)、[server/internal/store/migrations/20261114100100_inspection_run_devices.sql:2](../../server/internal/store/migrations/20261114100100_inspection_run_devices.sql:2)。

   **问题：**旧实现允许 `inspection_run` 任务继续处理 `running` 状态，新实现的 `plan` 只接收 `queued`。迁移只增加 `device_total`，没有为旧的运行中记录生成设备任务或转换状态。

   **触发场景：**旧版本巡检执行到一半时升级，数据库保留 `running` 的运行记录和等待重试／租约到期的旧 `inspection_run` 任务。新 worker 领取后因状态不为 `queued` 返回 `nil`，队列删除任务；该轮没有设备任务可继续，直到创建满一小时被定时器标为失败，期间还会阻止同一巡检任务再次运行。

   **建议的修法：**为拆分前的未完成运行提供一次性转换：在事务内固定目标和检查配置、创建设备任务，或者明确终止旧运行并允许重新发起。不能把“旧运行尚未转换”当作“已经规划完成”。

**检查过、在当前代码中确认成立的关键点：**

- 新增终端路由有最低角色检查；打开终端绑定申请人 ID，会话和回放限管理员、申请人及审批人，回放读取前写审计。
- IM 配置仅 admin 可改；解绑检查归属；卡片操作重新读取绑定用户的角色，审批复用 `actions.Decide`，禁止自批，终端审批不通过 IM 决定。
- 飞书 HTTP 回调在分发前校验签名并解密；企微校验签名、接收方及配置的应用身份；钉钉 HTTP 回调拒绝接入。事件去重使用数据库唯一键。
- Edge 终端默认关闭，系统用户和 shell 取自机主配置；能力清除发生在启动业务之前，shell 启动还会检查 ambient／inheritable 集合。终端输出窗口、输入队列和单帧大小有限制。
- 数据源保存／重置已改为事务内准备快照、提交后直接发布；MCP 结果脱敏持有实际调用所属会话的凭据快照。
- 工作流定义增加深度上限，步骤保存截断路径，受影响的非一元条件拒绝使用不完整值；原始动作输出不再复制进 viewer 可读的工作流步骤。
- Kubernetes 直连增加实际响应读取上限；概览及智能体结果保留缺失和资源截断信息。
- 本轮 4 份迁移未发现重复版本号，迁移入口允许乱序补入；所查 SQL 的外部值通过参数传入。

**没能核实的地方：**

- 审查基于 `7ff1383e..aafaf33248572c3a3849034cf33ce841a2b836b5` 的后端增量，并核对了前三轮报告。开始和结束时工作树均干净；未修改文件、未写测试、未运行测试或构建、未启动服务、未操作数据库。
- 上述发现依据静态调用链、依赖源码和明确时序推导，未实际执行泄密、超大响应、shell 副作用或故障恢复场景。飞书 SDK 行为按仓库锁定的 `v3.12.2` 公开源码核对。
- 未连接真实 PostgreSQL，无法确认现场已有数据上的迁移结果、查询计划和锁等待；未验证真实三家 IM 平台的卡片协议、令牌错误码及投递效果。
- 未在 Linux 实机验证能力集合、PTY、进程清理和 systemd 沙箱。代码明确保留了调用 `setsid` 脱离会话的进程可能存活这一限制，本轮没有将其另列为已证实缺陷。