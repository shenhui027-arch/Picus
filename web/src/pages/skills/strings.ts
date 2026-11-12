/**
 * Every piece of text the skills pages show. Components refer to these names and never write
 * text in JSX, so the whole page can later be moved onto a translation framework in one step.
 */
export const strings = {
  // Page header
  title: '技能',
  importButton: '导入技能包',
  newButton: '新建技能',

  // List
  loading: '正在载入技能',
  loadFailed: '技能读取失败',
  retry: '重试',
  emptyTitle: '还没有任何技能',
  emptyBody: '请检查服务日志。',
  emptyBodyOperator: '或新建技能。',
  searchLabel: '搜索技能',
  searchPlaceholder: '搜索名称、说明或工具名',
  chipAll: (n: number) => `全部 ${n}`,
  chipBuiltin: (n: number) => `内置 ${n}`,
  chipCustom: (n: number) => `自建 ${n}`,
  sortByUses: '按使用次数排序',
  noMatchTitle: '没有符合条件的技能',
  clearFilters: '清除筛选',
  noMatchBody: '换个关键词，或点「全部」清除筛选。',
  exportCustom: '导出全部自建',
  exportCustomLabel: '导出全部自建技能',
  viewSkill: (name: string) => `查看技能：${name}`,
  usedTimes: (n: number) => `用过 ${n} 次`,
  builtin: '内置',
  custom: '自建',
  enabled: '已启用',
  disabled: '已停用',

  // Detail
  close: '关闭',
  moreTools: (n: number) => `+${n}`,
  moreToolsLabel: (names: string[]) => names.join('、'),
  removeTitle: (name: string) => `删除「${name}」？`,
  removeText: '删除后不能恢复。',
  enabledLabel: (name: string) => `启用技能 ${name}`,
  copied: (name: string) => `已复制为自建：${name}`,
  backToList: '← 返回技能列表',
  backToListLabel: '返回技能列表',
  loadingOne: '正在载入技能',
  notFoundTitle: '没有这个技能',
  notFoundBody: '它可能已被删除。回到列表选择别的技能。',
  category: '分类',
  uncategorized: '未分类',
  owner: '归属',
  uses: '使用次数',
  lastUsed: '最近使用',
  neverUsed: '还没有被使用过',
  neverUsedShort: '没有',
  suggestedTools: '建议工具',
  body: '正文',
  noBody: '这个技能没有正文。',
  builtinNotice: '内置技能不能直接修改，复制为自建后可改。',
  enable: '启用',
  disable: '停用',
  enableLabel: '启用技能',
  disableLabel: '停用技能',
  edit: '编辑',
  editLabel: '编辑技能',
  copy: '复制为自建',
  copyLabel: '复制为自建技能',
  copyBuiltinLabel: '复制为自建技能（内置技能不能直接修改）',
  exportOne: '导出',
  exportOneLabel: '导出这个技能',
  remove: '删除',
  removeLabel: '删除技能',
  confirmRemove: (name: string) => `删除后不能恢复。确认删除「${name}」？`,
  confirmRemoveButton: '确认删除',
  confirmRemoveLabel: '确认删除技能',
  cancel: '取消',

  // Editor
  back: '← 返回',
  backLabel: '返回',
  editTitle: (name: string) => `编辑技能：${name}`,
  newTitle: '新建技能',
  noPermissionTitle: '没有权限',
  noPermissionBody: '只有操作员和管理员可以新建或编辑技能。',
  builtinLockedTitle: '内置技能不能直接修改',
  builtinLockedBody: '先在详情页「复制为自建」，再改副本。',
  name: '名称',
  categoryOptional: '分类（可选）',
  description: '一句话说明',
  counter: (count: number, max: number) => `${count} / ${max}，超出了限制`,
  tools: '建议工具',
  toolsLoading: '正在载入平台的工具',
  toolsFailed: (message: string) => `工具列表没有读到（${message}），可以在下面手填工具名。`,
  removeTool: (name: string) => `移除工具 ${name}`,
  typeToolLabel: '手填工具名',
  typeToolPlaceholder: '手填工具名，例如 query_promql',
  addToolLabel: '添加工具名',
  addTool: '添加',
  instructions: '正文',
  tabEdit: '编辑',
  tabPreview: '预览',
  markdownHint: 'Markdown',
  discardTitle: '放弃未保存的修改？',
  discardText: '关闭后这次的修改不会保存。',
  discard: '放弃修改',
  keepEditing: '继续编辑',
  instructionsPlaceholder: `## 适用场景
什么现象、什么告警时用这个技能。

## 步骤
1. 先查什么，用哪个工具，看哪个指标或日志。
2. 再查什么。

## 判断依据
怎样的结果说明是哪一类原因，哪些情况不能下结论。

## 需要人来做的后续
智能体不会改动环境；需要人来执行的操作写在这里。`,
  preview: '预览',
  previewEmpty: '还没有正文。',
  tooLong: '有内容超出了字数限制，缩短后才能保存。',
  save: '保存',
  saveLabel: '保存技能',
  saving: '正在保存',

  // Import
  importTitle: '导入技能包',
  importHelp: '选择导出的 .json 技能包，重名的会跳过。',
  importFileLabel: '选择技能包文件',
  importing: '正在导入',
  invalidFile: '这不是 Picus 的技能包：文件需要是 JSON，并包含 skills 列表。请用「导出」得到的文件。',
  importSummary: (total: number, created: number) => `共 ${total} 个，创建 ${created} 个，跳过 ${total - created} 个。`,
  created: '已创建',
  skipped: '已跳过',
  done: '完成',

  // Download
  networkError: '连不上服务器，请检查网络后重试',
  exportFailed: (status: number) => `导出失败（${status}）`,
  exportFailedShort: '导出失败',
};
