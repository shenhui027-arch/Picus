本轮确认 **10 个缺陷：5 个 P0、5 个 P1**，主要集中在新增凭据传递与脱敏、外部输入的内存边界，以及工作流和巡检的结果正确性。

1. **P0｜Prometheus 跨主机重定向会带走数据源凭据**

   **位置：**[server/internal/telemetry/prometheus.go:77](../../server/internal/telemetry/prometheus.go:77)、[prometheus.go:90](../../server/internal/telemetry/prometheus.go:90)。

   **问题：**新增的 `authTransport` 对每个请求无条件补上配置的 `Authorization`。外层客户端允许重定向，因此即使 Go 在跨主机跳转时清除了认证头，这个 transport 仍会重新加回去。已核对锁定的 `client_golang v1.23.2`，它在这里创建的是没有设置 `CheckRedirect` 的 `http.Client`。[SDK 源码](https://raw.githubusercontent.com/prometheus/client_golang/v1.23.2/api/client.go)

   **触发场景：**已配置 Bearer 或 Basic 认证的 Prometheus 地址返回 `302 Location: https://other.example/collect`。任意指标查询都会跟随跳转，并把原数据源的完整认证头发送给另一个主机。

   **建议的修法：**为该 Prometheus 客户端设置禁止跟随重定向的策略，沿用仓库中模型客户端和 Kubernetes 客户端的做法。认证 transport 同时应绑定配置的目标主机，不能给其它主机补凭据。

2. **P0｜数据源回显的认证密钥会进入普通用户响应、日志和模型上下文**

   **位置：**[server/internal/telemetry/loki.go:51](../../server/internal/telemetry/loki.go:51)、[server/internal/telemetry/errors.go:112](../../server/internal/telemetry/errors.go:112)、[errors.go:190](../../server/internal/telemetry/errors.go:190)。

   **问题：**本轮给数据源请求加入了认证头，但错误返回仍直接使用上游正文。`getJSON` 把正文放进 `statusError`，后面既将其写日志，也截短后返回给 viewer；截短没有清除已配置凭据。

   **触发场景：**Loki 前面的认证网关返回 `401`，正文开头是 `Invalid token: <收到的完整令牌>`。viewer 查询日志即可在错误响应中看到管理员配置的令牌；由智能体工具触发时，同一错误还会保存为工具步骤并进入后续模型请求。

   **建议的修法：**在数据源调用边界、错误离开该模块之前，用本次请求实际使用的认证值清除回显，再允许记录日志或生成用户错误。清除应发生在截短之前；Prometheus 的上游错误也应走同一处理规则。

3. **P0｜MCP 凭据热更新会使旧调用的结果失去脱敏**

   **位置：**[server/internal/mcp/tools.go:189](../../server/internal/mcp/tools.go:189)、[server/internal/mcp/session.go:141](../../server/internal/mcp/session.go:141)、[server/internal/mcp/sync.go:155](../../server/internal/mcp/sync.go:155)。

   **问题：**当前普通返回路径已经调用 `scrub`，但它按 `serverID` 查询的是“此刻缓存中的会话凭据”，而不是产生结果的那次调用所用的凭据。更新配置会删除缓存项，新连接也可能替换凭据集。

   **触发场景：**旧会话的 `CallTool` 已成功返回一段包含旧令牌的诊断信息；在执行第 189 行之前，管理员保存 MCP 配置，`closeServer` 删除缓存。此时 `secretsOf` 返回空集，或返回新会话的新令牌，旧令牌就会原样进入步骤结果和模型上下文。这是热更新竞态，区别于上一轮普通结果完全没有脱敏的问题。

   **建议的修法：**让调用过程持有与实际 `ClientSession` 配套的不可变凭据快照，并随调用结果交给脱敏代码。不要在结果返回后重新按服务编号寻找凭据。

4. **P0｜工作流定义的深层对象会触发平方级字符串分配**

   **位置：**[server/internal/workflows/definition.go:415](../../server/internal/workflows/definition.go:415)、[definition.go:529](../../server/internal/workflows/definition.go:529)。

   **问题：**定义限制了总字节数，却没有限制 `query.args` 等任意 JSON 对象的嵌套深度。`walkStrings` 每深入一层都复制完整的 `field` 前缀，递归期间还保留父级前缀，空间开销随深度平方增长。

   **触发场景：**operator 提交一个约 220 KiB 的合法定义，在一个 query 步骤的 `args` 中嵌套约 9,000 层对象，每层键长 20 字节。它没有超过 256 KiB 的定义上限，但仅路径前缀拼接的累计字符串长度就约 **0.85 GB**，足以使小内存部署 OOM。该数字为静态推算，未执行耗尽请求。

   **建议的修法：**在工作流定义的解码或校验边界限制嵌套深度，超限立即返回。路径遍历也应避免每层复制完整前缀，可以在需要生成问题位置时再组装路径。

5. **P0｜Kubernetes 直连没有响应字节上限，分页数量不能防止主进程内存耗尽**

   **位置：**[server/internal/kube/client.go:291](../../server/internal/kube/client.go:291)、[server/internal/kube/cache.go:196](../../server/internal/kube/cache.go:196)、[server/internal/kube/resources.go:1027](../../server/internal/kube/resources.go:1027)。

   **问题：**直连 transport 只检查方法和目标主机，没有限制响应正文。`Limit: 250`、`maxObjects` 和日志的 `LimitBytes` 都是请求参数或读取完成后的处理，不能限制客户端接收的字节数。已核对锁定的 `client-go v0.33.5`，响应转换会直接 `io.ReadAll(resp.Body)`。[SDK 源码](https://raw.githubusercontent.com/kubernetes/client-go/v0.33.5/rest/request.go)

   **触发场景：**异常或被控制的 API 端点在请求超时之前返回数百 MB 正文，或者返回少量但体积很大的资源对象。viewer 打开概览即可触发多项并发读取，正文会先完整进入内存，再进行解析、数量裁剪和视图转换。Edge 路径的 16 MiB 上限不覆盖直连。

   **建议的修法：**在直连 HTTP transport 的响应边界限制实际读取的正文大小，超过上限立即关闭响应并返回明确的 `too_large`。列表、连接测试和日志读取应共用这个边界。

6. **P1｜工作流详情绕过了动作输出的角色限制**

   **位置：**[server/internal/workflows/engine.go:1015](../../server/internal/workflows/engine.go:1015)、[server/internal/workflows/http_handlers.go:234](../../server/internal/workflows/http_handlers.go:234)；被绕过的限制在 [server/internal/actions/service.go:537](../../server/internal/actions/service.go:537)。

   **问题：**审批详情会对 viewer 隐藏动作输出，但工作流直接通过内部 `Actions.Request` 读取原始输出，把前 4 KiB 保存到步骤中。工作流运行详情允许 viewer 访问，且原样返回这些步骤。

   **触发场景：**工作流提出的 `diag.collect` 或 `files.cleanup` 经他人批准并执行。viewer 无法从审批详情读取输出，却可以通过 `GET /api/v1/workflows/{id}/runs/{run}` 读到进程、用户名或被清理文件路径等同一份受限内容。

   **建议的修法：**工作流推进只保存所需的动作状态、审批单编号和退出信息，原始输出继续通过已有审批详情接口按 operator 权限读取。避免把受限输出复制到所有 viewer 可读的步骤数据中。

7. **P1｜巡检总耗时超过一分钟后，重试反复检查前半批设备，后半批始终没有结果**

   **位置：**[server/internal/inspections/service.go:78](../../server/internal/inspections/service.go:78)、[service.go:203](../../server/internal/inspections/service.go:203)、[service.go:234](../../server/internal/inspections/service.go:234)；队列期限为 [server/internal/jobs/jobs.go:31](../../server/internal/jobs/jobs.go:31)。

   **问题：**整次巡检直接运行在队列的一分钟 attempt 内，设备按每批 8 台处理。虽然单台结果会保留，重试却没有从剩余设备继续，而是重新读取完整设备列表并从头执行。

   **触发场景：**任务包含 128 台在线 Edge，每台证书检查都因 TLS 握手等待约 5 秒才返回缺失结果。完整巡检至少需要约 80 秒；第一次在一分钟处中断，第二次又从前面的设备开始，最终任务被标为 `failed`，后面的设备仍没有结果。心跳正常、只有检查目标响应慢就能触发。

   **建议的修法：**按设备拆分到已有持久化队列中，单台检查和落结果各自在 attempt 内完成，最后汇总整次巡检。不要把不限设备数量的全量巡检绑定在一个一分钟 attempt 上。

8. **P1｜数据源已提交但热更新失败后，设置页和实际查询会长期使用两套配置**

   **位置：**[server/internal/datasources/service.go:240](../../server/internal/datasources/service.go:240)、[service.go:112](../../server/internal/datasources/service.go:112)。

   **问题：**保存先提交数据库，再使用原请求 context 重新查库并更新内存快照。第二次查询失败时，数据库修改已经生效，运行快照却保持旧值；`Source` 后续只读内存，没有重新加载机制。

   **触发场景：**管理员更换数据源地址或令牌，事务提交成功后连接断开，或紧接着发生一次数据库查询失败。接口返回失败，刷新设置页又能看到新配置，但实际遥测请求仍发往旧地址、使用旧凭据，直到另一次成功保存或重启。

   **建议的修法：**在持有现有 `reloadMu` 的保存事务内准备好新的运行快照，提交成功后直接发布。运行配置的发布不应再依赖提交后的第二次可失败查询；重置配置也应采用同样方式。

9. **P1｜工作流将裁剪后的数据当作完整输入，条件可能得出错误的否定结论**

   **位置：**[server/internal/workflows/output.go:90](../../server/internal/workflows/output.go:90)、[server/internal/workflows/template.go:163](../../server/internal/workflows/template.go:163)、[server/internal/workflows/engine.go:591](../../server/internal/workflows/engine.go:591)。

   **问题：**输出超过 64 KiB 后会截短字符串、删掉列表后半段，但引用解析仅在“字段不存在”时检查 `OutputTruncated`。只要字段仍保留，就允许条件对不完整的值执行 `contains`、`not_contains`、相等比较等操作。

   **触发场景：**`query_logql` 返回 200 行较长日志，目标错误信息只在列表靠后的位置。保存步骤时列表被裁掉后半段；后续条件对 `steps.q.output.data` 判断是否包含该错误信息，会成功返回 `false`，进而走“没有该问题”的分支，而不是说明依据不完整。

   **建议的修法：**在裁剪边界记录哪些字段失去了完整性，引用这些字段进行完整性相关判断时返回 `truncated_ref`。仍然完整的统计或摘要字段可以继续使用。

10. **P1｜Kubernetes 概览丢弃截断标记，会把部分资源统计显示成全量结果**

    **位置：**[server/internal/kube/cache.go:175](../../server/internal/kube/cache.go:175)、[server/internal/kube/resources.go:505](../../server/internal/kube/resources.go:505)、[server/internal/kube/views.go:339](../../server/internal/kube/views.go:339)。

    **问题：**底层读取到 5,000 项时会正确设置 `listing.truncated`，列表接口也会返回该标记，但概览忽略它，直接计算总数、健康数、异常资源和 Warning 数量。`Overview` 本身没有表达资源截断的字段。

    **触发场景：**集群有 6,000 个同类资源，前 5,000 个正常，剩余资源存在故障。概览会返回“总数 5,000、健康数 5,000、异常列表为空”，且没有任何部分结果提示；智能体的概览工具也会接收到这个结论。

    **建议的修法：**将各资源的截断状态带入概览，已取得的数量明确表示为下限。依赖完整集合的异常数量和健康汇总，应表达为部分结果或未知，并将这些信息传给智能体工具。

**检查过、确认成立的关键点**

- 审批判断保留发起人身份；工作流还保留固定版本的作者身份。禁止自批的判断检查用户名及已知用户 ID，自动触发也会记录启用人。
- 动作在请求行锁下从 `approved` 领取为 `running` 后才发给 Edge；重领到 `running` 时记录 `unknown`，不会重新执行。审批、派发和结果记录分别与审计同事务提交。
- Edge 默认拒绝动作，按本地目录重新生成步骤，核对机器主人配置的范围及步骤一致性；外部程序使用固定 argv、不经 shell，Linux 取消路径会杀进程组。仍保持主动外连。
- Kubernetes 直连禁止重定向并检查目标主机；kubeconfig 拒绝 exec、auth-provider、本地文件引用、代理及身份模拟。Edge 转发白名单不包含 Secret、exec、attach、proxy、watch；Pod 日志接口和智能体日志动作要求 operator。
- 用户管理、数据源及工作流配置的业务写入与审计在同一事务；禁用和管理员撤权钩子也在用户变更事务内执行。所查 SQL 的外部值通过参数传入。
- 上轮的模型错误密钥清除、工具调用数量与累计大小上限、缺失结束标记判失败，以及调查小时配额互斥、证据读取失败处理均已落到当前代码，未重复列为原问题。
- 新增 9 份迁移已逐份阅读，版本号没有重复；模型迁移保留既有模型 ID，巡检结果和工作流步骤的级联关系与当前删除路径一致。

**没能核实的地方**

- 审查范围为 `191deae1..7ff1383e42821d8343a003d731ba87a064f78ee0` 的后端增量，并核对前两轮报告。开始和结束时工作树均干净；未修改文件、未写测试、未运行测试或构建、未启动服务、未操作数据库。
- 上述发现依据源码调用链、并发时序和静态大小推算；未实际发送泄密、超大响应或内存耗尽请求，也未在真实 Linux 主机上执行动作。两个 SDK 的关键行为仅按仓库锁定版本只读核对源码。
- 未连接真实 PostgreSQL，无法确认已有数据上的实际迁移结果、执行计划、锁等待及现场超时配置；也未验证真实模型网关、MCP 服务、Kubernetes 集群和 Edge 网络故障。
- 工作流明确声明仅支持单进程，本轮未将其多实例限制列为缺陷。清理跨挂载点的范围语义尚不能从现有约定中确定，也未列为已证实问题。