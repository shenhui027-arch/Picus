import { createComponentImplementation, type ReactCatalogComponent } from '@a2ui/react';
import { Catalog, type FunctionImplementation } from '@a2ui/web_core';
import { basicCatalog } from '@a2ui/web_core/catalogs/basic/v1';
import { CommonSchemas } from '@a2ui/web_core/v1_0';
import { z } from 'zod';
import { Badge as UiBadge, type Tone as UiTone } from '../../../ui/Badge';
import { chartKinds, chartRanges, ChartView } from './ChartView';
import { IconView } from './icons';
import components from './components.json';
import { catalogId } from './format';

/**
 * The console's A2UI catalog: all of the basic catalog's components (styled through their CSS variables,
 * see `.picus-a2ui` in styles.css), with Icon drawn from the console's own icons, and Picus's own for what
 * operations answers are made of: Table, Stat, Badge, KeyValue and Chart. Media must come from the
 * console's own site (checked before rendering, see format.ts), and the openUrl function is left out: a
 * button only reports an event.
 */

const tones = z.enum(['good', 'warn', 'bad', 'neutral']).optional();
type Tone = z.infer<typeof tones>;

const uiTone = (tone: Tone): UiTone => (tone === 'good' ? 'ok' : tone === 'warn' ? 'warn' : tone === 'bad' ? 'bad' : 'neutral');

const toneText: Record<NonNullable<Tone>, string> = { good: 'text-ok', warn: 'text-warn', bad: 'text-bad', neutral: 'text-fg' };

const display = (value: unknown): string => {
  if (value === null || value === undefined) return '';
  if (typeof value === 'object') return JSON.stringify(value);
  return String(value);
};

const isNumeric = (value: unknown) => typeof value === 'number' || (typeof value === 'string' && /^[-+]?[\d,.]+\s*[%a-zA-Z/]*$/.test(value.trim()));

const cell = z.union([z.string(), z.number(), z.boolean(), z.null()]);

const TableApi = {
  name: 'Table',
  schema: z.object({
    columns: z.array(z.string()).min(1),
    rows: z.array(z.array(cell)),
    caption: CommonSchemas.DynamicString.optional(),
  }),
};

const Table = createComponentImplementation(TableApi, ({ props }) => (
  <div className="overflow-x-auto rounded-xl border border-panel-2 bg-bg/45">
    <table className="w-full border-collapse text-[13px] leading-5">
      {props.caption && <caption className="px-3 pt-2 text-left text-xs text-dim">{props.caption}</caption>}
      <thead className="bg-panel-2/60">
        <tr>
          {props.columns.map((column, index) => (
            <th key={index} className="whitespace-nowrap px-3 py-2 text-left text-xs font-medium text-dim">{column}</th>
          ))}
        </tr>
      </thead>
      <tbody>
        {props.rows.map((row, r) => (
          <tr key={r} className="border-t border-panel-2 hover:bg-panel-2/35">
            {props.columns.map((_, c) => (
              <td key={c} className={`min-w-[4.5em] px-3 py-2 align-top ${isNumeric(row[c]) ? 'text-right font-mono tabular-nums' : ''}`}>{display(row[c])}</td>
            ))}
          </tr>
        ))}
      </tbody>
    </table>
  </div>
));

const StatApi = {
  name: 'Stat',
  schema: z.object({
    label: CommonSchemas.DynamicString,
    value: CommonSchemas.DynamicValue,
    unit: CommonSchemas.DynamicString.optional(),
    hint: CommonSchemas.DynamicString.optional(),
    tone: tones,
  }),
};

const Stat = createComponentImplementation(StatApi, ({ props }) => (
  <div className="flex min-w-[8rem] flex-[1_1_8rem] flex-col gap-0.5 rounded-xl border border-panel-2 bg-bg/50 px-3 py-2">
    <span className="truncate text-xs text-muted">{props.label}</span>
    <span className={`font-mono text-xl font-semibold leading-7 tabular-nums ${toneText[props.tone ?? 'neutral']}`}>
      {display(props.value)}
      {props.unit && <span className="ml-0.5 text-[13px] font-normal text-muted">{props.unit}</span>}
    </span>
    {props.hint && <span className="text-xs leading-4 text-dim">{props.hint}</span>}
  </div>
));

const BadgeApi = {
  name: 'Badge',
  schema: z.object({ text: CommonSchemas.DynamicString, tone: tones }),
};

const Badge = createComponentImplementation(BadgeApi, ({ props }) => <UiBadge tone={uiTone(props.tone)}>{props.text}</UiBadge>);

const KeyValueApi = {
  name: 'KeyValue',
  schema: z.object({
    items: z.array(z.object({ label: z.string(), value: cell })),
  }),
};

const KeyValue = createComponentImplementation(KeyValueApi, ({ props }) => (
  <dl className="m-0 grid grid-cols-1 gap-2 sm:grid-cols-2">
    {props.items.map((item, index) => (
      <div key={index} className="flex items-baseline justify-between gap-3 rounded-xl border border-panel-2 bg-bg/50 px-3 py-2">
        <dt className="truncate text-xs text-muted">{item.label}</dt>
        <dd className="m-0 shrink-0 font-mono text-[13px] font-semibold tabular-nums text-fg">{display(item.value)}</dd>
      </div>
    ))}
  </dl>
));

const IconApi = {
  name: 'Icon',
  schema: z.object({ name: z.union([z.string(), z.object({ svgPath: z.string() })]) }),
};

const Icon = createComponentImplementation(IconApi, ({ props }) => <IconView name={props.name} />);

const ChartApi = {
  name: 'Chart',
  schema: z.object({
    kind: z.enum(chartKinds),
    title: CommonSchemas.DynamicString.optional(),
    unit: z.string().optional(),
    query: z.string().optional(),
    range: z.enum(Object.keys(chartRanges) as [keyof typeof chartRanges, ...(keyof typeof chartRanges)[]]).optional(),
    legend: z.string().optional(),
    items: z.array(z.object({ label: z.string(), value: z.number(), series: z.string().optional() })).optional(),
    value: z.number().optional(),
  }),
};

const Chart = createComponentImplementation(ChartApi, ({ props }) => <ChartView {...props} />);

const own: ReactCatalogComponent[] = [Table, Stat, Badge, KeyValue, Icon, Chart];
const ownNames = new Set(own.map(c => c.name));
const names = new Set(components.components);
const basic = [...basicCatalog.components.values()].filter(c => names.has(c.name) && !ownNames.has(c.name));
const functions = [...basicCatalog.functions.values()].filter(f => f.name !== 'openUrl') as FunctionImplementation[];

export const assistantCatalog = new Catalog<ReactCatalogComponent>(catalogId, '1.0', [...basic, ...own], functions);
