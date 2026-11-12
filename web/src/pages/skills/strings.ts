/**
 * Every piece of text the skills pages show. Components refer to these names and never write
 * text in JSX, so the whole page can later be moved onto a translation framework in one step.
 */
export const strings = {
  // Page header
  title: '技能',
  intro: '把一类问题的排查方法写成技能：说明、步骤和建议用的工具。',
  howItWorks: '智能体在对话和事件调查开始时会看到已启用技能的名称与一句话说明，判断相关时再加载全文。技能只是排查方法的文字，不会给智能体增加工具或权限。',
  importButton: '导入技能包',
  newButton: '新建技能',

  // List
  loading: '正在载入技能',
  loadFailed: '技能读取失败',
  retry: '重试',
  emptyTitle: '还没有任何技能',
  emptyBody: '内置技能会在服务启动时写入；如果这里是空的，请检查服务日志。',
  emptyBodyOperator: '也可以新建技能，或导入技能包。',
  searchLabel: '搜索技能',
  searchPlaceholder: '搜索名称、说明或工具名',
  chipAll: (n: number) => `全部 ${n}`,
  chipBuiltin: (n: number) => `内置 ${n}`,
  chipCustom: (n: number) => `自建 ${n}`,
  sortByUses: '按使用次数排序',
  noMatchTitle: '没有符合条件的技能',
  noMatchBody: '换个关键词，或点「全部」清除筛选。',
  usesNote: '使用次数是智能体加载技能全文的次数。',
  exportCustom: '导出全部自建',
  exportCustomLabel: '导出全部自建技能',
  viewSkill: (name: string) => `查看技能：${name}`,
  usedTimes: (n: number) => `用过 ${n} 次`,
  builtin: '内置',
  custom: '自建',
  enabled: '已启用',
  disabled: '已停用',

  // Detail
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
  suggestedTools: '建议工具（只是提示，技能不会给智能体增加工具）',
  body: '正文',
  noBody: '这个技能没有正文。',
  builtinNotice: '内置技能随产品更新，不能直接修改；复制为自建后可以改。',
  enable: '启用',
  disable: '停用',
  enableLabel: '启用技能',
  disableLabel: '停用技能',
  edit: '编辑',
  editLabel: '编辑技能',
  copy: '复制为自建',
  copyLabel: '复制为自建技能',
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
  builtinLockedBody: '内置技能随产品更新。先在详情页「复制为自建」，再改副本。',
  name: '名称',
  nameHint: '不能与已有技能重名。',
  categoryOptional: '分类（可选）',
  categoryHint: '可以输入新分类，也可以选已有的。',
  description: '一句话说明',
  descriptionHint: '智能体先只看到名称和这一句，靠它判断要不要加载全文，写清楚适用什么问题。',
  counter: (count: number, max: number, over: boolean) => `${count} / ${max}${over ? '，超出了限制' : ''}`,
  tools: '建议工具',
  toolsHint: '只是写给智能体的提示，告诉它这个技能通常用哪些工具；不会增加工具，也不会给它额外的权限。',
  toolsLoading: '正在载入平台的工具',
  toolsFailed: (message: string) => `工具列表没有读到（${message}），可以在下面手填工具名。`,
  removeTool: (name: string) => `移除工具 ${name}`,
  typeToolLabel: '手填工具名',
  typeToolPlaceholder: '手填工具名，例如 query_promql',
  addToolLabel: '添加工具名',
  addTool: '添加',
  instructions: '正文（Markdown）',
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
  previewEmpty: '左边写正文，这里实时预览。',
  tooLong: '有内容超出了字数限制，缩短后才能保存。',
  save: '保存',
  saveLabel: '保存技能',
  saving: '正在保存',

  // Import
  importTitle: '导入技能包',
  importHelp: '选择从 Picus 导出的 .json 技能包。重名的技能会跳过，不会覆盖已有的。',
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
