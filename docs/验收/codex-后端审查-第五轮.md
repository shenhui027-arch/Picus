# Codex 后端只读审查（第五轮）

范围：`90bb358f..07f5a717`（终端第二版、日志概览、第四轮修复）。模型 gpt-6.1-sol，只读。

本轮确认 5 个新缺陷：1 个 P0、3 个 P1、1 个 P2，涉及日志解析资源耗尽、终端窗口作废竞态、上传结果误判，以及日志证据和工具结果的不完整处理。

1. **P0：一条数字密集的长日志可触发平方级处理，造成服务拒绝服务。**

   **位置：** [server/internal/logpattern/mask.go:318](../../server/internal/logpattern/mask.go:318)、[mask.go:347](../../server/internal/logpattern/mask.go:347)、[mask.go:38](../../server/internal/logpattern/mask.go:38)。

   **问题：** 每遇到一个短数字，`tokenize` 都会调用 `numericKey`，后者对该数字之前的**整个日志前缀**执行 `strings.Fields` 和 `strings.Join`。`MaxTokens` 在完整分词结束后才生效，因此没有限制这里的工作量；日志概览的 context 超时也不能中止这段计算。

   **触发场景：** Loki 返回一条由 `"1 "` 重复 100,000 次组成的日志，约 200 KB，低于现有响应体上限。解析时会反复扫描、拆分、复制越来越长的前缀，产生平方级 CPU 开销和累计分配；并发读取这类日志可耗尽服务资源。这个结论来自代码与复杂度推导，没有运行危险载荷，也没有测量实际耗时或峰值内存。

   **建议的修法：** 将 `numericKey` 改为只检查当前位置之前的有界关键词后缀，避免重建完整前缀；在分词过程中落实处理上限，而不是分完后才截断。

2. **P1：目录列表请求能在窗口作废后继续向 Edge 发起读取。**

   **位置：** [server/internal/terminal/files.go:566](../../server/internal/terminal/files.go:566)、[files.go:595](../../server/internal/terminal/files.go:595)、[terminal.go:253](../../server/internal/terminal/terminal.go:253)、[terminal.go:317](../../server/internal/terminal/terminal.go:317)。

   **问题：** 目录列表先读取并检查窗口，随后直接登记内存中的传输，没有像上传、下载一样在窗口行锁内重新确认有效状态。窗口作废时，如果没有对应的内存记录，`signalEnded` 直接返回；后来的登记又会创建一个未结束的内存窗口。

   **触发场景：** 一个当前没有活动会话或传输的窗口，目录列表请求通过 `fileWindow` 后暂停；管理员随后作废窗口并收到成功响应；目录请求恢复后，`reserveTransfer` 创建新的内存记录，继续调用 `OpenFile`，返回受管机器上的目录内容。已作废窗口也不再属于后台扫描的活动窗口，因此这次读取不会被该扫描补取消。

   **建议的修法：** 让目录列表复用上传、下载的窗口锁定方式：在窗口行锁内确认有效状态并登记取消句柄，事务完成后再请求 Edge。这样作废与登记就有明确的先后关系。

3. **P1：上传提交后的未知结果被记成确定失败，文件实际可能已经覆盖成功。**

   **位置：** [server/internal/edge/files.go:582](../../server/internal/edge/files.go:582)、[files.go:592](../../server/internal/edge/files.go:592)、[server/internal/terminal/files.go:545](../../server/internal/terminal/files.go:545)。

   **问题：** Edge 已向文件子进程提交上传后，如果 5 秒内没有收到最终状态，会返回 `FileReasonIO`；代码本身也明确承认此时文件可能已经就位。但服务端把这个 `FileClosed` 当成“确定未写入”，记录普通失败，没有进入已有的 `uncertain` 分支。提交后读取子进程状态失败，也存在同样的问题。

   **触发场景：** 子进程已经完成 `rename`，但在回报最终状态前被暂停或异常退出。Edge 返回 `io_error`，接口和审计记录显示传输失败，目标文件却已经新建或覆盖。用户据此重试，或者认为受管环境没有变化，都会得到错误判断。

   **建议的修法：** 协议明确区分“确认失败”和“提交后结果未知”；后者映射到服务端的 `uncertain`，并记录 `file_in_place: "unknown"`。只有收到子进程明确结果，才能认定成功或确定失败。

4. **P1：故障窗取数失败时，仍会把模板标为“已消失”，并给出确定的零计数。**

   **位置：** [server/internal/logpattern/compare.go:34](../../server/internal/logpattern/compare.go:34)、[server/internal/telemetry/logoverview.go:959](../../server/internal/telemetry/logoverview.go:959)、[logoverview.go:974](../../server/internal/telemetry/logoverview.go:974)。

   **问题：** 排序只接收 `BaselineUnread`，防止基线没读全时误报“新增”；反方向没有对应处理。只要故障窗中某模板计数为零、基线计数不少于 10，就会标成 `gone`，无论故障窗是否读取失败或只做了抽样。

   **触发场景：** 基线有 20 条相同错误，故障窗也仍存在该错误；故障窗的日志读取临时返回 502，随后基线读取成功。响应虽然整体标明扫描不完整，该模板仍返回 `change: "gone"`、`count: 0`、`estimated: false`。这会把“没有读到证据”变成“错误已经消失”，并传给调查智能体。

   **建议的修法：** 把故障窗对应类别的完整性也传入排序；没有完整读取时，不根据零条观测认定模板消失，也不把该零值作为确定计数。已读取到的日志仍可正常作为正向证据。

5. **P2：`read_result` 无法取回部分已经保存的大结果。**

   **位置：** [server/internal/agent/handle.go:63](../../server/internal/agent/handle.go:63)、[handle.go:149](../../server/internal/agent/handle.go:149)、[server/internal/agent/engine.go:579](../../server/internal/agent/engine.go:579)。

   **问题：** JSON 对象只要包含至少两个元素的顶层数组，就会选择该数组分页。当数组以外的字段已经超过首屏预算时，首屏退回直接截断原文，但后续 `page` 仍只返回所选数组，丢弃数组前后的字段。因此，“其余内容可通过 `read_result` 获取”的提示并不成立。

   **触发场景：** 工具返回 `{"items":[1,2],"report":"……约 20 KB 的诊断文本……"}`，整体远小于 2 MB 保存上限。在 12 KB 首屏预算下，`report` 后半段被截掉；调用 `read_result` 只能取到 `1`、`2`，随后显示没有更多内容，无法读取诊断文本的尾部，`contains` 也搜索不到它。

   **建议的修法：** 当数组以外的内容无法完整放入首屏时，对整份结果使用已有的字节分段模式，并让首屏与后续读取采用同一种切分方式。这样无需引入新的读取接口。

**检查过、确认没有问题的关键点**

- 新增终端路由有角色限制，窗口使用检查申请人身份；录制回放按申请人、审批人及管理员限定访问，并在发送内容前写审计。
- 终端审批继续禁止申请人自批，录制及传输次数由审批人决定；没有发现本轮新增可让智能体直接绕过审批执行终端操作的工具入口。
- 会话的 `opening` 记录在向 Edge 发起 shell 请求前落库；名额计数与取锁分开执行，避免沿用等待锁之前的计数快照。实际上传、下载也在窗口锁内预占传输记录。
- Linux 文件子进程设置终端用户的 UID、GID 和附加组，使用空环境；上传通过临时文件提交，不覆盖模式使用禁止替换的原子操作或等价回退。
- 本轮 telemetry、MCP 的凭据脱敏修复使用对应请求或会话的凭据快照；短凭据不再因长度门槛漏过脱敏。
- 会话角色上限、巡检检查项快照、旧巡检运行的升级中断处理，以及全部 4 份新增迁移均已静态检查，未发现另外可确认的新缺陷。

**没能核实的地方**

- 未连接 PostgreSQL，无法实证现有数据上的迁移执行、锁等待及查询计划；并发结论来自事务和锁顺序审阅。
- 未运行 Linux Edge，无法实证目标系统上的 capability、systemd 沙箱、文件系统兼容性及子进程故障时序。
- 未连接真实 Loki、模型提供方或 IM 平台，无法核实生产规模下的预算效果，以及平台端幂等、重发和长连接的实际行为。
- 按要求未运行测试、构建、服务或环境变更命令，未修改任何文件。审查基于 `90bb358f..07f5a717dad1d56a149112b1fa044f07ef49c462`；结束时 HEAD 未变化，工作树干净。