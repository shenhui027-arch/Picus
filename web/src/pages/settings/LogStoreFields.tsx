import { CheckCircle2, ChevronDown, ChevronRight, RotateCcw, ShieldAlert, XCircle } from 'lucide-react';
import { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Badge, Button, Field, Input, TagInput } from '../../ui';
import {
  ecsDefaultFields,
  isValidLogIndexPattern,
  type Draft,
  type LogFieldMapping,
  type TestSourceResult,
} from './api';

const fieldKeys: readonly (keyof LogFieldMapping)[] = [
  'timestamp',
  'service',
  'level',
  'trace_id',
  'message',
  'host',
  'environment',
];

export function LogStoreFields({
  draft,
  change,
  fieldError,
  expandFieldsSignal = 0,
}: {
  draft: Draft;
  change: (patch: Partial<Draft>) => void;
  fieldError: (field: keyof Draft) => string | undefined;
  expandFieldsSignal?: number;
}) {
  const { t } = useTranslation('datasources');
  const [fieldsOpen, setFieldsOpen] = useState(false);

  useEffect(() => {
    if (expandFieldsSignal > 0) setFieldsOpen(true);
  }, [expandFieldsSignal]);
  const fields: LogFieldMapping = { ...ecsDefaultFields, ...(draft.fields ?? {}) };
  const isEcsDefault = fieldKeys.every(key => fields[key] === ecsDefaultFields[key]);

  const updateField = (key: keyof LogFieldMapping, value: string) => {
    change({ fields: { ...fields, [key]: value } });
  };

  return (
    <div className="flex flex-col gap-4 border-t border-panel-2 pt-4">
      <Field
        label={t('form.environment')}
        hint={t('form.environmentHint')}
        error={fieldError('environment')}
      >
        {control => (
          <Input
            {...control}
            value={draft.environment ?? ''}
            onChange={event => change({ environment: event.target.value })}
            placeholder={t('form.environmentPlaceholder')}
            spellCheck={false}
            className="font-mono"
          />
        )}
      </Field>

      <Field
        label={t('form.indices')}
        hint={t('form.indicesHint')}
        error={fieldError('indices')}
      >
        {control => (
          <TagInput
            {...control}
            mono
            max={32}
            value={draft.indices ?? []}
            accept={isValidLogIndexPattern}
            onChange={indices => change({ indices })}
            placeholder={t('form.indicesPlaceholder')}
          />
        )}
      </Field>

      <div className="rounded-lg border border-panel-2 bg-bg/40 p-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <button
            type="button"
            aria-expanded={fieldsOpen}
            onClick={() => setFieldsOpen(open => !open)}
            className="motion-fast inline-flex items-center gap-1.5 text-[13px] font-medium text-fg transition-colors hover:text-accent-fg"
          >
            {fieldsOpen ? <ChevronDown size={14} aria-hidden /> : <ChevronRight size={14} aria-hidden />}
            <span>{t('form.fields.title')}</span>
            {!isEcsDefault && <Badge tone="accent">{t('form.fields.custom')}</Badge>}
          </button>
          <Button
            size="sm"
            variant="ghost"
            disabled={isEcsDefault}
            onClick={() => change({ fields: { ...ecsDefaultFields } })}
          >
            <RotateCcw size={13} aria-hidden />
            {t('form.resetEcs')}
          </Button>
        </div>
        <p className="mt-1 text-xs leading-4 text-dim">{t('form.fields.hint')}</p>
        {fieldError('fields') && (
          <p role="alert" className="mt-1.5 text-xs text-bad-text">
            {fieldError('fields')}
          </p>
        )}
        {fieldsOpen && (
          <div className="mt-3 grid grid-cols-1 gap-3 sm:grid-cols-2">
            {fieldKeys.map(key => (
              <Field key={key} label={t(`form.fields.${key}`)}>
                {control => (
                  <Input
                    {...control}
                    value={fields[key]}
                    onChange={event => updateField(key, event.target.value)}
                    placeholder={ecsDefaultFields[key]}
                    spellCheck={false}
                    className="font-mono text-xs"
                  />
                )}
              </Field>
            ))}
          </div>
        )}
      </div>
    </div>
  );
}

const engineLabel = (engine?: string): string => {
  if (!engine) return '';
  if (engine.toLowerCase() === 'opensearch') return 'OpenSearch';
  if (engine.toLowerCase() === 'elasticsearch') return 'Elasticsearch';
  return engine;
};

export function LogStoreProbeCard({ result }: { result: TestSourceResult }) {
  const { t } = useTranslation('datasources');
  const ok = result.status === 'ok';
  const forbidden = result.status === 'forbidden';
  const checked = result.indices_checked ?? [];
  const accessibleSet = new Set(result.indices_accessible ?? []);
  const indexErrors = result.indices_errors ?? {};
  const detected = engineLabel(result.detected_engine || result.engine);

  return (
    <div
      className={`ui-reveal flex flex-col gap-2 rounded-lg border px-3 py-2.5 text-xs ${
        ok
          ? 'border-ok/30 bg-ok-soft/40 text-fg'
          : forbidden
            ? 'border-warn/40 bg-warn-soft/50 text-fg'
            : 'border-bad/30 bg-bad-soft/40 text-fg'
      }`}
    >
      <div className="flex items-start gap-2">
        {ok ? (
          <CheckCircle2 size={15} aria-hidden className="mt-0.5 shrink-0 text-ok" />
        ) : forbidden ? (
          <ShieldAlert size={15} aria-hidden className="mt-0.5 shrink-0 text-warn" />
        ) : (
          <XCircle size={15} aria-hidden className="mt-0.5 shrink-0 text-bad" />
        )}
        <div className="min-w-0 flex-1 space-y-1">
          <div className="flex flex-wrap items-center gap-1.5">
            <span className="font-medium">
              {t(`probe.status.${result.status}`, { defaultValue: result.detail || result.status })}
            </span>
            {detected && (
              <Badge tone={ok ? 'ok' : 'neutral'}>
                {detected}
                {result.version ? ` ${result.version}` : ''}
              </Badge>
            )}
            {result.cluster_name && (
              <span className="font-mono text-[11px] text-muted">
                {t('probe.cluster', { name: result.cluster_name })}
              </span>
            )}
            {result.value !== undefined && result.value > 0 && ok && (
              <span className="tabular-nums text-[11px] text-dim">
                {t('status.ms', { ms: result.value })}
              </span>
            )}
          </div>
          {result.code && (
            <p className="m-0 text-[12px] leading-4 text-muted">
              {t(`probe.code.${result.code}`, {
                value: result.value ?? 0,
                accessible: result.indices_accessible?.length ?? 0,
                total: checked.length,
                defaultValue: result.detail,
              })}
            </p>
          )}
        </div>
      </div>

      {checked.length > 0 && (
        <div className="border-t border-panel-2/80 pt-2">
          <p className="mb-1.5 text-[11px] font-medium text-muted">
            {t('probe.indicesSummary', {
              accessible: result.indices_accessible?.length ?? 0,
              total: checked.length,
            })}
          </p>
          <ul className="m-0 flex list-none flex-col gap-1 p-0">
            {checked.map(pattern => {
              const errCode = indexErrors[pattern];
              const idxOk = !errCode && accessibleSet.has(pattern);
              const tone = idxOk ? 'ok' : errCode === 'forbidden' ? 'warn' : 'bad';
              const statusKey = idxOk
                ? 'ok'
                : errCode === 'forbidden' || errCode === 'index_not_found' || errCode === 'unreachable'
                  ? errCode
                  : 'failed';
              return (
                <li key={pattern} className="flex items-center justify-between gap-2 font-mono text-[11px]">
                  <span className="min-w-0 truncate text-fg">{pattern}</span>
                  <Badge tone={tone}>
                    {t(`probe.indexStatus.${statusKey}`, { code: errCode })}
                  </Badge>
                </li>
              );
            })}
          </ul>
        </div>
      )}
    </div>
  );
}
