/**
 * Every piece of text this module shows. Components refer to these names and never write text
 * inline, so moving to translation files later means replacing this one object.
 */
export const strings = {
  // Report panel: frame
  reportTitle: '根因报告',
  noAutoTitle: '没有自动调查',
  statusQueued: '排队中',
  statusInvestigating: '调查中',
  statusPending: '待人确认',
  statusConfirmed: '已确认',
  statusRejected: '已否定',
  statusInconclusive: '未能得出结论',
  statusFailed: '失败',
  statusSkipped: '没有发起',
  evidenceGapCount: (evidence: number, gaps: number) => `依据 ${evidence} 项 · 缺口 ${gaps} 项`,
  runSummary: (span: string, calls: number, ago: string) => `用时 ${span} · ${calls} 次工具调用 · ${ago}`,
  waited: (span: string) => `已等待 ${span}`,
  investigated: (span: string) => `已调查 ${span}`,
  modelName: (name: string) => `模型 ${name}`,
  triggerAuto: '自动',
  triggerManual: '手动',
  latestMark: '（最新）',
  historyCount: (n: number) => `历史报告 ${n} 份`,

  // Loading and failure
  loading: '正在载入根因报告',
  loadingOlder: '正在载入这份历史报告',
  loadFailed: '根因报告读取失败',
  retry: '重试',

  // No report / skipped
  neverInvestigated: '这个事件还没有调查过。',
  skippedFallback: '这个事件没有发起自动调查。',
  noModel: '还没有配置事件调查用的默认模型',
  // The admin hint wraps a link: before + link text + after.
  noModelHintAdminBefore: '。请先到 ',
  noModelHintAdminAfter: ' 指定。',
  noModelHintOther: '。请联系管理员配置。',
  modelsLinkLabel: '设置 → 模型',
  startButton: '发起调查',
  rerunButton: '重新分析',
  busy: '这个事件已经有一份调查在进行',

  // Running
  queuedNote: '已加入队列，前面的调查结束后会开始。',
  investigatingNote: '正在取证…调查只读取数据，结束后会给出带依据的结论，或如实说明没查清。',

  // Report body
  rootCause: '根因',
  rejectedRootCause: '被否定的根因候选',
  windowLabel: '时间窗',
  objectLabel: '对象',
  evidence: '依据',
  evidenceCollected: '已取到的依据',
  noEvidence: '没有取到任何可用的依据。',
  gapsLead: (n: number) => `还缺 ${n} 项：`,
  suggestedActions: '建议操作',
  actionsNotice: '这些只是建议，平台不会自动执行；审批与执行功能在后续版本提供。',
  actionReadonly: '只读 · 低风险',
  actionApproval: '写操作 · 需审批',
  actionTicket: '变更 · 走工单',
  candidateNotice: '由模型生成。它是候选结论，做关键决定前请核对依据。',
  viewProcess: '查看调查过程',

  // Review
  confirmButton: '确认根因',
  rejectButton: '不是这个原因',
  confirmPrompt: '确认后这份报告会记为人工确认的结论，并写入审计。',
  rejectPrompt: '标记后这份报告会记为「不是这个原因」，并写入审计。',
  confirmSubmit: '确认',
  rejectSubmit: '确认否定',
  cancel: '取消',
  noteLabel: '备注（可选）',
  someone: '有人',
  noteSuffix: (note: string) => `：${note}`,
  confirmedBy: (when: string) => `于 ${when} 确认`,
  rejectedBy: (when: string) => `于 ${when} 认为不是这个原因`,

  // Evidence and steps
  stepMissing: '找不到这条依据对应的调用记录',
  stepsLoading: '正在读取调用记录…',
  stepsFailed: (message: string) => `调用记录读取失败：${message}`,
  processLoading: '正在读取调查过程…',
  processFailed: (message: string) => `调查过程读取失败：${message}`,
  processEmptyRunning: '还没有记录到步骤。',
  processEmpty: '这次调查没有留下步骤记录。',
  argumentsTitle: '参数',
  resultTitle: '结果（模型看到的内容）',
  noResult: '没有返回内容。',
  truncated: '结果已截断',
  stepRunning: '进行中',
  stepOk: '成功',
  stepError: '失败',
  stepDenied: '被拒绝',

  spanSeconds: (s: number) => `${s} 秒`,
  spanMinutes: (m: number, s: number) => `${m} 分 ${s} 秒`,
  spanHours: (h: number, m: number) => `${h} 小时 ${m} 分`,

  // Network
  offline: '连不上服务器，请检查网络后重试',
  requestFailed: (status: number) => `请求失败（${status}）`,

  // Settings section
  autoTitle: '自动调查',
  autoIntro: '新事件创建时自动发起一次调查。调查只读取数据，产出的是候选结论，需要人确认。',
  autoAdminOnly: '只有管理员可以修改自动调查设置。',
  autoEnabled: '启用自动调查',
  autoEnabledHint: '关闭后，新事件不会自动调查；仍可在事件页手动发起。',
  autoSeverities: '按级别开启',
  autoSeveritiesHint: '默认只对 P1、P2 开启。',
  autoConcurrent: '同时进行的调查数上限',
  autoConcurrentHint: '1 到 8。超出的调查排队等待。',
  autoSave: '保存',
  autoSaved: '已保存',
  autoLoading: '正在载入设置',
  autoLoadFailed: '自动调查设置读取失败',
  autoModelOk: (name: string) => `事件调查的默认模型：${name}`,
  autoModelMissing: '没有配置事件调查的默认模型',
  autoModelMissingHint: '没有配置时不会发起自动调查，事件页会如实显示原因。',
  autoModelGo: '去配置模型',
  autoModelUnknown: '暂时读不到模型配置，无法确认是否已指定默认模型。',
};
