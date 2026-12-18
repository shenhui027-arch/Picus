# @picus/ui

用于操作台、运维工具和数据密集型界面的 React 组件。宿主提供 React 19，组件包只发布 ESM、类型声明、样式和本说明。支持服务端渲染。无需 Picus 后端、路由、国际化框架、图标库或 Tailwind。

## 安装和使用

把安装包放在项目目录，执行 `npm install ./picus-ui-0.10.0.tgz`。使用可以导入 CSS 的构建工具，在应用入口引入一次样式。

```tsx
import { useState } from 'react';
import { Button, Field, Input, PicusProvider } from '@picus/ui';
import '@picus/ui/styles.css';

export default function Example() {
  const [value, setValue] = useState('');
  return (
    <PicusProvider theme="dark" density="compact">
      <Field label="服务名称" hint="按服务筛选">
        {control => <Input {...control} value={value} onChange={e => setValue(e.target.value)} />}
      </Field>
      <Button disabled={!value} onClick={() => setValue('')}>清空</Button>
    </PicusProvider>
  );
}
```

`PicusProvider` 输出一个 div，默认浅色、舒适密度。它在当前 DOM 子树内设置变量、字体、前景和背景，不会改写 html 或 body。可在同一页嵌套或并列不同主题。挂载到 body 的弹层请把挂载点设在主题范围内，或在弹层内再次渲染 Provider。

| 控件 | 约定 |
| --- | --- |
| PicusProvider、PicusMark | `theme` 取 light 或 dark。舒适密度 comfortable 的标准控件高 36px、表格行最小高 48px，紧凑密度 compact 分别为 32px 和 40px。鸟标按需使用。 |
| Button、IconButton、buttonClass | 点击按钮默认为普通按钮。提交请显式传 `type="submit"`。加载时传 `loading`，图标按钮必填 `label`。链接用 `buttonClass` 保留导航语义。 |
| Field、Input、Textarea | 将 Field 生成的属性传给输入项，以关联标签、提示和错误。传入错误后自动替换提示。 |
| Segmented、Switch | 分段选择使用 `value/options/onChange`，方向键跳过禁用项。开关基于原生复选框，用 `checked/onCheckedChange` 或 `defaultChecked`，需提供可访问名称。 |
| Table、TableScroll、THead、TBody、Tr、Th、Td | 使用原生表格。给横向滚动区命名。排序由宿主持有，活动列使用 `sort` 和 `onSort`。可点击行支持 Enter 和空格，行内控件单独处理点击。 |
| Pagination | 页码从 1 开始，使用 `page/pageCount/onPageChange`。上页、下页、导航区名称由调用方提供。 |
| Badge、StatusDot、DataState、Notice、Skeleton、SkeletonRows | 列表首载使用 SkeletonRows，传入本地化 label 和预计行数 rows。 状态文字由调用方提供。缺失、空结果、错误、加载和过期分别用 missing、empty、error、loading、stale。保留旧数据时应标明更新时间，并提供重试。 |
| DetailHeader、Disclosure、Timeline、TimelineItem、SeriesLegend | 详情支持标题级别、标题旁的 `status`、元信息和操作插槽。折叠保留内容状态。图例由宿主持有选择，单选隔离某系列，再次点击返回 null，显示全部。 |
| TrendLine | 按真实时间间隔绘制单条趋势。传入升序的 `[时间, 数值或 null]` 序列 `points`、首尾采样时间 `range` 和同单位正步长 `step`。缺失或超过一个步长的间隔断线，单个样本保留为点。提供 `label`、`formatTime`、`formatValue`、`gapLabel`、`missing`。鼠标悬停、触摸拖动或方向键逐点读数。可选 `bounds` 指定最小显示范围。 |
| StateTimeline | 传入 `label` 和按显示顺序排列的 `items`。每项包含唯一的 `key`、`time`、`status`，可配 `tone` 和 `detail`。宿主决定状态及其证据。 |
| CountFilter | 受控的单选筛选组。沿用 Segmented 的键盘操作，每个选项另带 `count`，零值仍显示。 |
| DetailTable | 传入 `label`、`rows`、`rowKey`、`columns` 和 `missing`。每列包含 `key`、`label` 和 `render`，表头与内容共享 `align` 和 `className`，可选 `sort` 与 `onSort`。宿主管理排序、筛选和详情选择，空值使用缺失提示。 |
| DetailGrid | 使用 `fields` 描述详情字段。每项包含 `label`、`value`，可选 `key`、补充说明 `note` 和整行展示的 `fullWidth`。仅当值为 null 或 undefined 时使用 `missing`。内容宽度达到 560px 时排成两列，小于 260px 时标签在值上方。 |
| CheckList | 传入 `items`，每项包含唯一的 `key`、核查对象 `label`、带文字的结果 `status` 和可选依据 `detail`。空数组不渲染。由宿主判断采集是否完整，并通过 `aria-label` 为列表命名。 |
| ComparisonTable | 传入 metric、before、after 三个表头，rows 含 key、label 和前后两列值。missing 仅替代 null 或 undefined，数值 0 保留。传入 change 表头可展示第四列，rows[].change 由调用方按相同单位计算，缺任意一侧时留空。单位和采样时段由调用方标注。容器宽度不超过 440px 时，指标名独占一行，长值可换行。 |
| PropagationGraph | aria-label 命名传播图，paths 每项提供唯一 key 和有序 nodes。节点 key 表示实体身份，label 可传首尾导航链接。pathLabel 从 1 开始编号，sharedLabel 接收共用节点的路径数，单条路径内重复经过只计一次。点击路径按钮或用空格、回车选中，再次激活取消。选中后同步突出其他路径中的同一节点。窄屏自动纵向排列，空路径不展示。pageSize 默认为 8，仅挂载当前页。previousLabel、nextLabel 可提供翻页按钮译文。翻页后焦点移至首条路径，共享计数与选中高亮跨页保留，点击分页栏中的已选路径可取消。 |
| FactList | 用原生 dl 配对展示字段。传入 facts 数组，每项含 label、value 和可选的稳定 key。默认 aligned 对齐多行，inline 适合紧凑摘要，标签和值一起换行。空数组不占位，缺失值请显式传入 MissingValue。 |
| GroupSummary、EvidencePanel | 摘要的 `title` 可放主事件链接，`severity`、`count`、`metadata`、`status` 和 `actions` 均可选。子节点放成员或证据。证据区默认由三级标题命名，`headingLevel` 支持 2 至 4，`subject` 为证据主体，`facts` 为标签和值，`children` 为图表或原文，`actions` 放后续操作。 |
| FilterBar、StatusLabel、TimeLabel、MissingValue | 为筛选组提供 `label`，筛选条件由宿主管理，清空操作放在 `actions`。状态点旁的文字必填。时间的 `dateTime` 传机器可读值，`children` 与可选的第二行 `secondary` 传格式化内容。缺失值的 `label` 描述缺失原因，默认显示破折号。 |

## 故障组与证据

宿主决定分组、取数和复核逻辑。为会重排的事实提供稳定的 `key`。用 `null` 或 `undefined` 区分缺失值，保留有效的零。整段数据不可用时在证据区放 `DataState`，并通过 `action` 提供重试。

```tsx
import { Badge, EvidencePanel, GroupSummary, MissingValue, StatusLabel, TimeLabel } from '@picus/ui';

export function Summary({ failures }: { failures: number | null }) {
  return (
    <GroupSummary title={<a href="/incidents/7">支付超时</a>} count="3 起事件"
      severity={<Badge tone="bad">P1</Badge>} status={<StatusLabel tone="warn">待确认</StatusLabel>}>
      <EvidencePanel title="触发证据" subject="payment-api" facts={[
        { label: '采样时间', value: <TimeLabel dateTime="14:32">14:32 UTC+8</TimeLabel> },
        { label: '请求失败', value: failures ?? <MissingValue label="未采集请求数" /> },
      ]} />
    </GroupSummary>
  );
}
```

表格默认继承当前密度，单个 `Table` 可用 `density="compact"` 或 `density="comfortable"` 覆盖。证据区默认内边距为 16px，嵌入已有容器时可覆盖 `--picus-evidence-padding`。组件保留标题、链接、按钮与表格原生语义，操作请用独立的链接或按钮，避免给整块摘要绑定点击。

## 主题与样式

组件类、动画与变量以 `picus-` 或 `--picus-` 为前缀。可通过 Provider 的 `style` 或自有类覆盖变量，按需设置 `--picus-accent`、`--picus-on-accent`、`--picus-focus`、`--picus-font`、`--picus-radius` 等。更换颜色后要同时复查文字和焦点对比度。包内控件遵循系统减少动效设置。表单提示、单位、时间格式、分页文案和业务状态由接入项目本地化。

同列短状态可在表格容器上设置 `--picus-badge-min-width: 4.5em`，并将表头和单元格的 `align` 同设为 `center`。徽标会居中显示两到三个汉字，更长的译文会自然撑开。变量只作用于当前容器，普通行内标签仍按内容定宽。

## 统一换色

控制台、独立组件包和示例站共用 [palette.css](src/palette.css)。浅色以冷白 `#EBECEE`、银灰 `#BCBBBF` 和钴蓝 `#2457D6` 为基准，深色采用炭黑 `#101112`、石墨灰 `#1B1D1F` 和酸黄绿 `#CEFA46`。调整对应主题的 `--picus-primary`，主按钮和鸟标会一起变化。表格选中底色使用 `--picus-silver`，交互控件的浅蓝底色从主色派生，红色保留给故障与危险操作。浅色的链接、焦点和图表线条由 `--picus-action-ink` 控制，默认跟随主色。需要提高文字对比度时，可单独覆盖这个变量。导航选中态由 `--picus-nav-active` 和 `--picus-nav-on-active` 控制。使用深底或浅底按钮时，请同时核对 `--picus-on-accent` 的文字对比度。可在独立项目中按作用域覆盖。

```tsx
<PicusProvider theme="dark" style={{ '--picus-primary': '#cefa46', '--picus-on-accent': '#171d08' }}>
  <Button>查看调查</Button>
</PicusProvider>
```

| 用途 | 组件库变量 |
| --- | --- |
| 页面、侧栏、卡片、浮层 | `--picus-bg/sidebar/panel/float` |
| 标题与正文、辅助信息、次要信息 | `--picus-fg/muted/dim` |
| 界面字体与等宽字体 | `--picus-font/mono` |
| 健康、警告、故障、信息 | `--picus-ok/warn/bad/info` |
| 图形填色与分类色 | `--picus-plot-ok/plot-warn/plot-bad`、`--picus-series-1` 至 `--picus-series-6` |
| 过渡时长及曲线 | `--picus-fast/base/slow/ease` |

表中斜线分隔的名称共用 `--picus-` 前缀。组件与业务页面只引用语义变量。控制台在 `src/styles.css` 注册 Tailwind 和画布别名。图表按所在容器的主题取色。构建时从同一份色板读取离线图表和独立拓扑图需要的实际色值。打印保留白色纸面，终端保留用户选择的 ANSI 方案。

## 控制台布局和动效

- 需要对照画布时用右侧详情卡。沿用拓扑的顺序，先显示对象与状态，再显示关键指标和趋势，最后是影响、来源与操作。查看、加载和编辑时预留相同宽度，内容区独立滚动，画布控件保持可见。
- 查证据、看调查过程和确认结论时用居中弹卡。标题和关闭入口保持可见，长内容按阅读顺序共用一处纵向滚动。关闭后将焦点还给触发控件。
- 进入与退出使用组件库的快、常规、慢三档时长。浮层淡入淡出，侧卡只做短距离位移。长列表分批出现时将额外等待控制在 80 毫秒以内。系统要求减少动效时取消位移和等待。
- 复查浅深两套主题的正文、次要文字、焦点和选中态。分类图例与故障状态用色分开，并保留状态文字或图标。

## 维护和发布

在 Picus 仓库的 `web/` 目录使用锁定的工具链。组件代码位于 `packages/ui/src`。控制台直接引用同一份源码，主题与报表导出由 `src/styles.css` 映射，控制台专属组件仍在 `src/ui`。示例使用本地数据，不请求平台接口。

```sh
pnpm install --frozen-lockfile
pnpm ui:dev
pnpm typecheck
pnpm exec vitest run packages/ui/tests
pnpm ui:build
pnpm ui:pack
pnpm ui:preview
```

- `ui:dev` 启动独立文档站。`ui:preview` 生成可直接打开的 `ui-preview/index.html`，可用 `#history` 试用可筛选、排序的实例趋势和状态变化，用 `#review` 定位事件复核，用 `#checks` 对比完整和部分采集的实例详情，或用 `#evidence` 查看可切换指标、日志和缺失追踪的故障组示例。
- `ui:build` 单独编译 ESM 和类型。`ui:pack` 会重新构建，在 web 目录生成版本化的 tgz。安装包不含演示页、测试、服务端或 React 副本。
- 发布新版本时同步更新包版本和文档中的安装文件名。在空白 React 项目安装 tgz，检查类型、SSR、浏览器加载、键盘与主题隔离。确认目标私有仓库、作用域和访问权限后，对同一份 tgz 执行 `npm publish ./picus-ui-0.10.0.tgz --registry <私有仓库地址> --access restricted`。本项目无自动发布步骤。
