import { CheckCircle2, Info, ShieldAlert, Sparkles, Wand2, XCircle } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Badge, Button, type Tone } from '../../ui';
import { isLogStoreKind, type InspectSourceResult, type LogFieldMapping, type SourceKind } from './api';

const fieldKeys: readonly (keyof LogFieldMapping)[] = [
  'timestamp',
  'service',
  'level',
  'trace_id',
  'message',
  'host',
  'environment',
];

const confidenceTone = (level: string | undefined): Tone => {
  if (level === 'high') return 'ok';
  if (level === 'medium') return 'warn';
  return 'neutral';
};

function ChipList({ title, items, max = 16, mono = true }: { title: string; items?: string[]; max?: number; mono?: boolean }) {
  if (!items || items.length === 0) return null;
  const shown = items.slice(0, max);
  const rest = items.length - shown.length;
  return (
    <div className="flex flex-col gap-1">
      <span className="text-[11px] font-medium text-dim">{title}</span>
      <div className="flex flex-wrap gap-1">
        {shown.map(item => (
          <span
            key={item}
            className={`max-w-full [overflow-wrap:anywhere] rounded border border-line bg-bg/70 px-1.5 py-0.5 text-[11px] text-fg ${mono ? 'font-mono' : ''}`}
          >
            {item}
          </span>
        ))}
        {rest > 0 && (
          <span className="px-1 py-0.5 text-[11px] tabular-nums text-dim">+{rest}</span>
        )}
      </div>
    </div>
  );
}

/** Structured read-only inspection result card for all 7 external datasources. */
export function SourceInspectCard({
  result,
  onApplyFields,
}: {
  result: InspectSourceResult;
  onApplyFields?: (fields: Partial<LogFieldMapping>) => void;
}) {
  const { t } = useTranslation('datasources');
  const ok = result.status === 'ok';
  const warn = result.status === 'empty' || result.status === 'forbidden';
  const logStore = isLogStoreKind(result.kind as SourceKind);
  const caps = result.capabilities ? Object.entries(result.capabilities) : [];
  const preview = result.preview_rows ?? [];
  const hasInferredFields = result.status === 'ok' && (result.sampled_count ?? 0) > 0 &&
    fieldKeys.some(k => Boolean(result.fields?.[k]));

  return (
    <section
      aria-label={t('inspect.title')}
      className={`ui-reveal flex min-w-0 flex-col gap-3 [overflow-wrap:anywhere] rounded-xl border p-3 text-xs ${
        ok
          ? 'border-accent/40 bg-panel/70 text-fg'
          : warn
            ? 'border-warn/40 bg-warn-soft/40 text-fg'
            : 'border-bad/40 bg-bad-soft/40 text-fg'
      }`}
    >
      <header className="flex items-start gap-2">
        {ok ? (
          <CheckCircle2 size={15} aria-hidden className="mt-0.5 shrink-0 text-ok" />
        ) : warn ? (
          <ShieldAlert size={15} aria-hidden className="mt-0.5 shrink-0 text-warn" />
        ) : (
          <XCircle size={15} aria-hidden className="mt-0.5 shrink-0 text-bad" />
        )}
        <div className="min-w-0 flex-1 space-y-1">
          <div className="flex flex-wrap items-center gap-1.5">
            <span className="font-semibold text-fg">{t('inspect.title')}</span>
            <Badge tone={ok ? 'ok' : warn ? 'warn' : 'bad'}>
              {t(`inspect.status.${result.status}`, { defaultValue: result.status })}
            </Badge>
            {result.version && (
              <Badge tone="neutral" className="font-mono tabular-nums">
                {t('inspect.version', { version: result.version })}
              </Badge>
            )}
            {typeof result.sampled_count === 'number' && result.sampled_count > 0 && (
              <span className="tabular-nums text-[11px] text-dim">
                {t('inspect.sampled', { count: result.sampled_count })}
              </span>
            )}
          </div>
          {result.summary && <p className="m-0 text-xs leading-4 text-muted">{result.summary}</p>}
        </div>
      </header>

      {logStore && hasInferredFields && (
        <div className="flex flex-col gap-2 rounded-lg border border-panel-2 bg-bg/60 p-2.5">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span className="inline-flex items-center gap-1 text-[11px] font-semibold text-fg">
              <Sparkles size={12} aria-hidden className="text-accent-fg" />
              {t('inspect.inferredFields')}
            </span>
            {onApplyFields && (
              <Button
                size="sm"
                variant="primary"
                onClick={() => onApplyFields(result.fields!)}
              >
                <Wand2 size={12} aria-hidden />
                {t('inspect.applyFields')}
              </Button>
            )}
          </div>
          <ul className="m-0 grid list-none grid-cols-1 gap-1.5 p-0 sm:grid-cols-2">
            {fieldKeys.map(key => {
              const val = result.fields?.[key] ?? '';
              const conf = result.confidence?.[key];
              return (
                <li
                  key={key}
                  className="flex flex-wrap items-center justify-between gap-1.5 rounded border border-panel-2/80 bg-panel/50 px-2 py-1"
                >
                  <span className="min-w-0 truncate text-[11px] text-muted">
                    {t(`form.fields.${key}`)}
                  </span>
                  <span className="inline-flex min-w-0 max-w-full items-center gap-1.5">
                    <code className="min-w-0 font-mono text-[11px] text-fg">{val || '—'}</code>
                    {conf && (
                      <Badge tone={confidenceTone(conf)}>
                        {t(`inspect.confidence.${conf}`, { defaultValue: conf })}
                      </Badge>
                    )}
                  </span>
                </li>
              );
            })}
          </ul>
        </div>
      )}

      {caps.length > 0 && (
        <div className="flex flex-col gap-1">
          <span className="text-[11px] font-medium text-dim">{t('inspect.capabilities')}</span>
          <div className="flex flex-wrap gap-1">
            {caps.map(([cap, enabled]) => (
              <Badge key={cap} tone={enabled ? 'ok' : 'neutral'}>
                {t(`inspect.capNames.${cap}`, { defaultValue: cap })}
              </Badge>
            ))}
          </div>
        </div>
      )}

      <ChipList
        title={t('inspect.services', { count: result.detected_services?.length ?? 0 })}
        items={result.detected_services}
      />
      <ChipList
        title={t('inspect.receivers', { count: result.detected_receivers?.length ?? 0 })}
        items={result.detected_receivers}
      />
      <ChipList
        title={t('inspect.labels', { count: result.detected_labels?.length ?? 0 })}
        items={result.detected_labels}
      />
      <ChipList
        title={t('inspect.metrics', { count: result.detected_metrics?.length ?? 0 })}
        items={result.detected_metrics}
        max={12}
      />

      {result.recommendations && result.recommendations.length > 0 && (
        <div className="flex flex-col gap-1 rounded-lg border border-panel-2 bg-bg/60 p-2.5">
          <span className="inline-flex items-center gap-1 text-[11px] font-medium text-fg">
            <Info size={12} aria-hidden className="text-accent-fg" />
            {t('inspect.recommendations')}
          </span>
          <ul className="m-0 flex list-none flex-col gap-1 p-0 text-[11px] leading-4 text-muted">
            {result.recommendations.map((rec, i) => (
              <li key={i} className="flex items-start gap-1.5">
                <span aria-hidden className="text-accent-fg">•</span>
                <span>{rec}</span>
              </li>
            ))}
          </ul>
        </div>
      )}

      {preview.length > 0 && (
        <div className="flex flex-col gap-1">
          <span className="text-[11px] font-medium text-dim">
            {t('inspect.preview', { count: preview.length })}
          </span>
          <div className="flex max-h-40 flex-col gap-1.5 overflow-auto rounded-lg border border-line bg-code-bg p-2 font-mono text-[11px] leading-4 text-code-fg">
            {preview.slice(0, 5).map((row, idx) => (
              <div key={idx} className="break-all border-b border-panel-2/40 pb-1 last:border-b-0 last:pb-0">
                {JSON.stringify(row)}
              </div>
            ))}
          </div>
        </div>
      )}
    </section>
  );
}
