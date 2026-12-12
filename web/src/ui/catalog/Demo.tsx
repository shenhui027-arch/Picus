import { useEffect, useState } from 'react';
import { issueAt, useCatalogEntry, type FieldChange } from '../../lib/catalog';
import { Button } from '../Button';
import { Field, Input } from '../Input';
import { Switch } from '../Switch';
import { ChangeList, type FieldSpec } from './describe';
import { EntryMenu, IssueList, SourceBadge, useCanEditCatalog, useEntrySave } from './parts';

// Dev-only: the catalog parts wired to a real entry, as a module page would. Gallery shows it.

interface HostCheck {
  id: string;
  enabled?: boolean;
  params?: Record<string, number | { value: number }>;
}

const fields: FieldSpec[] = [
  { path: 'id', hidden: true },
  { path: 'enabled', label: '启用检查', format: v => (v ? '开' : '关') },
  { path: 'params.ratio_min', label: '负载/核数门槛', format: v => `${typeof v === 'object' && v ? (v as { value: number }).value : v} 倍` },
  { path: 'match.images', label: '匹配镜像' },
  { path: 'disable', render: c => (c.kind === 'added' ? `停用了内置规则「${String(c.after)}」` : `重新启用内置规则「${String(c.before)}」`) },
];

const sample: FieldChange[] = [
  { path: 'params.ratio_min', kind: 'changed', before: 2, after: 3 },
  { path: 'enabled', kind: 'changed', before: true, after: false },
  { path: 'disable', kind: 'added', item: true, after: 'JWT 令牌' },
  { path: 'match.images', kind: 'added', item: true, after: 'registry.corp/sr-fe' },
  { path: 'params.ratio_min', kind: 'removed', before: 4 },
];

const value = (p: HostCheck['params'], name: string) => {
  const v = p?.[name];
  return typeof v === 'object' ? v.value : v;
};

export function CatalogDemo() {
  const key = 'load_exceeds_cores';
  const entry = useCatalogEntry<HostCheck>('host-checks', key);
  const canEdit = useCanEditCatalog('host-checks');
  const saver = useEntrySave({ dir: 'host-checks', fields });
  const effective = entry.data?.effective;
  const [enabled, setEnabled] = useState(true);
  const [ratio, setRatio] = useState('');
  useEffect(() => {
    if (!effective) return;
    setEnabled(effective.enabled !== false);
    setRatio(String(value(effective.params, 'ratio_min') ?? ''));
  }, [effective]);

  const after = { ...effective, enabled, params: { ...effective?.params, ratio_min: Number(ratio) } };
  const ratioIssue = issueAt(saver.issues, 'params.ratio_min');

  return (
    <div id="catalog-demo" className="flex w-full flex-col gap-6">
      <div className="flex flex-wrap items-center gap-2"><SourceBadge source="builtin" /><SourceBadge source="file" /><SourceBadge source="ui" /></div>
      <div className="w-full max-w-[420px] rounded-lg border border-line bg-bg px-3 py-2.5"><ChangeList changes={sample} fields={fields} /></div>
      {entry.data && (
        <div className="flex w-full max-w-[420px] flex-col gap-4 rounded-xl border border-line bg-panel p-4">
          <div className="flex items-center gap-2">
            <span className="text-sm font-semibold">负载超过核数</span>
            <SourceBadge source={entry.data.source} />
            <span className="ml-auto"><EntryMenu dir="host-checks" entry={entry.data} title="负载超过核数" fields={fields} /></span>
          </div>
          <label className="flex items-center justify-between text-[13px]">启用检查<Switch checked={enabled} onCheckedChange={setEnabled} /></label>
          <Field label="负载/核数门槛" error={ratioIssue}>{c => <Input {...c} inputMode="decimal" value={ratio} onChange={e => setRatio(e.target.value)} />}</Field>
          <IssueList issues={saver.issues.filter(i => !i.path.includes('ratio_min'))} />
          <div>
            <Button variant="primary" disabled={!canEdit} onClick={() => saver.request({
              key, base_version: entry.data!.version, before: effective, after,
              value: { ...entry.data!.ui_value, id: key, enabled, params: { ...entry.data!.ui_value?.params, ratio_min: Number(ratio) } },
            })}>保存</Button>
          </div>
        </div>
      )}
      {saver.dialog}
    </div>
  );
}
