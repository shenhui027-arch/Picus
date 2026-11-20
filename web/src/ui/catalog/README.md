# 知识目录的界面编辑部件

各模块在自己的页面里编辑知识目录（主机检查、告警规则、脱敏、组件识别……），用这里的部件统一来源标记、保存确认、字段错误、版本历史、恢复和查看配置文件。数据和接口在 `lib/catalog.ts`。

## 规则

- **不给用户写 YAML。** 表单用开关、数值加单位、下拉、标签输入、阶梯编辑这类控件；保存时把表单映射成「界面层」的值（一个对象）交给接口，服务端写成 YAML。
- **界面层是补丁。** `entry.ui_value` 只含界面改过的字段，`entry.effective` 是合并后的生效值，`entry.below_value` 是去掉界面层之后的值（「恢复」的目标）。保存时只写和 `below_value` 不同的字段，没改的不要写进去，否则会把服务器文件的设置盖住。
- **字段名用业务语言。** 版本历史、保存确认、恢复确认里出现的字段都经过模块给的 `FieldSpec[]` 翻译，不要出现 `match`、`traits`、`dialect` 这类内部词。三种语言都要有。
- 「查看配置文件」只在 `EntryMenu` 的更多菜单里，给运维核对用，不要放进主流程。
- **按字段能力锁控件。** 每个类别的合并方式由服务端给出（`useFieldRules(dir)`，`fieldRule(rules, 'params.used_pct')`）：
  - `fixed`：现场不能改，控件只读，悬停显示 `note`；
  - `append`：列表只能追加，下层（服务器文件、系统默认）已有的元素删不掉——这些元素显示为锁定的标签，只有界面加的能删；
  - `replace`、`patch`：自由编辑。
  例如告警融合的标签列表、组件的端口列表是 `append`；组件的 kind 是 `fixed`；脱敏的 `disable` 各层累加，界面层不能重新启用服务器文件里停用的内置规则。
- **权限按类别。** 有的类别要 admin 才能改（脱敏、主机检查、告警规则），`useCanEditCatalog(dir)` 读服务端给的 `can_edit`，不要按角色写死。
- **回滚只针对界面修改。** 版本历史里服务器文件的变更只看不回滚；对比只在同一来源的版本之间。
- **不放凭据。** 知识目录里不能有密码、令牌、密钥一类字段（服务端有测试守着）；这类值留在各模块加密存储的字段里。

## 用法

```tsx
import { issueAt, useCatalogEntry } from '../../lib/catalog';
import { EntryMenu, IssueList, SourceBadge, useCanEditCatalog, useEntrySave, type FieldSpec } from '../../ui/catalog';

const fields: FieldSpec[] = [
  { path: 'id', hidden: true },                                       // 键字段不展示
  { path: 'enabled', label: t('field.enabled'), format: v => (v ? t('on') : t('off')) },
  { path: 'params.*', label: ([name]) => t(`param.${name}`), format: v => `${v}%` }, // * 匹配一段
  { path: 'disable', render: c => c.kind === 'added'                  // 整句
      ? t('disabledBuiltin', { name: ruleName(c.after) }) : t('enabledBuiltin', { name: ruleName(c.before) }) },
];

function CheckEditor({ id }: { id: string }) {
  const entry = useCatalogEntry<HostCheck>('host-checks', id);
  const saver = useEntrySave({ dir: 'host-checks', fields });
  const canEdit = useCanEditCatalog('host-checks');
  // …表单状态从 entry.data.effective 初始化…
  const save = () => saver.request({
    key: id,
    value: uiLayer,                 // 只含与 below_value 不同的字段，带上键字段
    base_version: entry.data!.version,
    before: entry.data!.effective,  // 用于确认框里列出「将要修改」
    after: formValue,
  });
  return (
    <>
      <header>
        {title} <SourceBadge source={entry.data.source} />
        <EntryMenu dir="host-checks" entry={entry.data} title={title} fields={fields} onTry={openTry} />
      </header>
      <Field label={t('param.used_pct')} error={issueAt(saver.issues, 'params.used_pct')}>…</Field>
      <IssueList issues={unclaimedIssues(saver.issues, ['params.used_pct', 'enabled'])} />
      <Button variant="primary" disabled={!canEdit} onClick={save}>{t('save')}</Button>
      {saver.dialog}
    </>
  );
}
```

新建一项（如新告警规则）：`saver.request({ key: 新名字, value, base_version: 0, before: null, after: value })`。

## 部件

| 部件 | 作用 |
|---|---|
| `SourceBadge` | 来源：系统默认 / 服务器文件 / 界面修改，悬停有完整说法 |
| `useEntrySave` | 保存流程：确认框列出将改的字段 → 可选变更说明 → 保存；字段错误留在 `issues`，用 `issueAt` 落到字段；成功后提示何时生效（已生效 / 下次检查时生效 / 下次发现时生效 / 重启平台后生效） |
| `EntryMenu` | 一项的「更多」菜单：版本历史、恢复（按下层自动叫「恢复为服务器文件中的设置」「恢复默认」或「删除」）、查看配置文件；可选「试一下」 |
| `VersionHistory` | 版本抽屉：每版的操作人、时间、说明和字段级变化；勾两版看差别；回滚前预览会改回哪些字段 |
| `RestoreDialog`、`ConfigFileDialog`、`SaveDialog` | 上面几个用到的对话框，也可单独用 |
| `ChangeList`、`ChangeLine` | 把字段级变化按 `FieldSpec` 写成人话：「负载/核数门槛 4 倍 → 3 倍」「+ 匹配镜像 registry.corp/sr-fe」 |
| `TryPanel` | 「试一下」的外框：输入、运行按钮、结果；模块调 `tryCatalog(dir, {key, value, input})` 或自己的接口 |
| `IssueList` | 没有落到字段上的错误（例如服务器上别的文件有误） |

## 字段级变化的规则（与服务端一致）

映射逐键比到叶子；纯值列表按集合比，每个增删的元素一条（`item: true`）；对象列表按 `name`/`id`/`family`/`role`/`port` 配对，配不上的元素整条增删；其它列表整体替换。界面层是补丁，所以一个字段「新增」读作「默认 → 值」，「移除」读作「值 → 默认」。

## 截图打磨

`/__ui`（开发环境）里有一个接真实接口的示例（`Demo.tsx`，主机检查 `load_exceeds_cores`）。
