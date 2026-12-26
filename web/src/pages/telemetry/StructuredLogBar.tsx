import { ArrowDownWideNarrow, ArrowUpNarrowWide, Database, Search } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Badge, Button, Input, Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '../../ui';
import type { LogSourceKind, TelemetryLogSource } from './common';
import type { StructuredLogFilter } from './logsApi';

const levelOptions = ['all', 'fatal', 'error', 'warn', 'info', 'debug'] as const;

export function sourceDisplayName(kind: LogSourceKind, source?: TelemetryLogSource): string {
  if (source?.label) return source.label;
  if (source?.name) return source.name;
  if (kind === 'elasticsearch') return 'Elasticsearch';
  if (kind === 'opensearch') return 'OpenSearch';
  return 'Loki';
}

export function LogSourceSelector({
  sources,
  value,
  onChange,
}: {
  sources: TelemetryLogSource[];
  value: LogSourceKind;
  onChange: (next: LogSourceKind) => void;
}) {
  const { t } = useTranslation('telemetry');
  const effectiveSources: TelemetryLogSource[] = sources.length > 0
    ? sources
    : [{ kind: 'loki', name: 'Loki', engine: 'loki' }];

  // When only Loki is configured and active, omit the extra selector so Loki UX stays 100% unchanged.
  if (effectiveSources.length === 1 && effectiveSources[0].kind === 'loki' && value === 'loki') {
    return null;
  }

  const list = effectiveSources.some(item => item.kind === value)
    ? effectiveSources
    : [...effectiveSources, { kind: value, name: sourceDisplayName(value), engine: value }];
  const current = list.find(item => item.kind === value);

  return (
    <Select value={value} onValueChange={v => onChange(v as LogSourceKind)}>
      <SelectTrigger
        aria-label={t('logs.structured.source')}
        className="w-auto min-w-[140px] shrink-0 gap-2"
      >
        <Database size={13} aria-hidden className="shrink-0 text-dim" />
        <SelectValue>{sourceDisplayName(value, current)}</SelectValue>
      </SelectTrigger>
      <SelectContent>
        {list.map(item => (
          <SelectItem key={item.kind} value={item.kind}>
            <span className="inline-flex items-center gap-1.5">
              <span>{sourceDisplayName(item.kind, item)}</span>
              {item.environment && (
                <span className="rounded bg-panel-2 px-1 py-0.5 font-mono text-[10px] text-dim">
                  {item.environment}
                </span>
              )}
            </span>
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  );
}

export function StructuredLogFilterRow({
  draft,
  onChange,
  activeSource,
  onClear,
}: {
  draft: StructuredLogFilter;
  onChange: (patch: Partial<StructuredLogFilter>) => void;
  activeSource?: TelemetryLogSource;
  onClear: () => void;
}) {
  const { t } = useTranslation('telemetry');
  const allowedIndices = activeSource?.indices ?? [];
  const selectedIndex = draft.indices?.[0] ?? '__all__';
  const hasAnyFilter = Boolean(
    draft.service ||
    draft.level ||
    draft.trace_id ||
    draft.host ||
    draft.keyword ||
    (draft.environment && draft.environment !== activeSource?.environment) ||
    (draft.indices && draft.indices.length > 0),
  );

  return (
    <div className="flex flex-wrap items-center gap-2 pt-0.5">
      <div className="relative min-w-[140px] flex-[1_1_150px] max-w-[200px]">
        <Input
          type="text"
          size="sm"
          aria-label={t('logs.structured.service')}
          placeholder={t('logs.structured.servicePlaceholder')}
          value={draft.service ?? ''}
          onChange={e => onChange({ service: e.target.value })}
          spellCheck={false}
          className="font-mono"
        />
      </div>

      <Select
        value={draft.level || 'all'}
        onValueChange={v => onChange({ level: v === 'all' ? '' : v })}
      >
        <SelectTrigger size="sm" aria-label={t('logs.structured.level')} className="w-auto min-w-[104px]">
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          {draft.level && !levelOptions.some(level => level === draft.level) && (
            <SelectItem value={draft.level}>{draft.level.toUpperCase()}</SelectItem>
          )}
          {levelOptions.map(lvl => (
            <SelectItem key={lvl} value={lvl}>
              {lvl === 'all' ? t('logs.structured.allLevels') : lvl.toUpperCase()}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>

      <div className="min-w-[140px] flex-[1_1_160px] max-w-[220px]">
        <Input
          type="text"
          size="sm"
          aria-label={t('logs.structured.traceId')}
          placeholder={t('logs.structured.traceIdPlaceholder')}
          value={draft.trace_id ?? ''}
          onChange={e => onChange({ trace_id: e.target.value })}
          spellCheck={false}
          className="font-mono"
        />
      </div>

      <div className="min-w-[120px] flex-[1_1_130px] max-w-[180px]">
        <Input
          type="text"
          size="sm"
          aria-label={t('logs.structured.host')}
          placeholder={t('logs.structured.hostPlaceholder')}
          value={draft.host ?? ''}
          onChange={e => onChange({ host: e.target.value })}
          spellCheck={false}
          className="font-mono"
        />
      </div>

      {activeSource?.environment ? (
        <Badge tone="neutral">
          {t('logs.structured.boundEnv', { env: activeSource.environment })}
        </Badge>
      ) : (
        <div className="min-w-[110px] flex-[0_1_140px]">
          <Input
            type="text"
            size="sm"
            aria-label={t('logs.structured.environment')}
            placeholder={t('logs.structured.environmentPlaceholder')}
            value={draft.environment ?? ''}
            onChange={e => onChange({ environment: e.target.value })}
            spellCheck={false}
            className="font-mono"
          />
        </div>
      )}

      {allowedIndices.length > 0 && (
        <Select
          value={selectedIndex}
          onValueChange={v => onChange({ indices: v === '__all__' ? [] : [v] })}
        >
          <SelectTrigger size="sm" aria-label={t('logs.structured.index')} className="w-auto min-w-[140px] max-w-[220px] font-mono">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value="__all__">{t('logs.structured.allIndices', { count: allowedIndices.length })}</SelectItem>
            {allowedIndices.map(pattern => (
              <SelectItem key={pattern} value={pattern}>
                <span className="font-mono text-xs">{pattern}</span>
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      )}

      <Button
        size="sm"
        variant="ghost"
        onClick={() => onChange({ order: draft.order === 'asc' ? 'desc' : 'asc' })}
      >
        {draft.order === 'asc' ? <ArrowUpNarrowWide size={13} aria-hidden /> : <ArrowDownWideNarrow size={13} aria-hidden />}
        {draft.order === 'asc' ? t('logs.structured.orderAsc') : t('logs.structured.orderDesc')}
      </Button>

      {hasAnyFilter && (
        <Button size="sm" variant="ghost" onClick={onClear}>
          {t('services.clearFilters')}
        </Button>
      )}
    </div>
  );
}

export function StructuredKeywordInput({
  value,
  onChange,
}: {
  value: string;
  onChange: (value: string) => void;
}) {
  const { t } = useTranslation('telemetry');
  return (
    <div className="relative min-w-0 flex-1">
      <Search size={14} aria-hidden className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 text-dim" />
      <Input
        type="text"
        aria-label={t('logs.structured.keyword')}
        placeholder={t('logs.structured.keywordPlaceholder')}
        value={value}
        onChange={e => onChange(e.target.value)}
        spellCheck={false}
        className="pl-8 font-mono"
      />
    </div>
  );
}
