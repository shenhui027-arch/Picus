import { AlertCircle, CheckCircle2, ChevronRight, Code2, Eye, Play, Sparkles } from 'lucide-react';
import { useLayoutEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Badge, Button, CopyButton, Drawer, Expand, Segmented, Spinner, Textarea } from '../../ui';
import { cx } from '../../ui/cx';
import { PageView } from '../reports/blocks/PageView';
import type { PageSnapshot } from '../reports/types';
import { useTestStep, type Definition, type Step, type StepStatus, type TestStepResponse, type TestUpstreamOutput, type Trigger } from './api';
import type { CachedStepTest } from './fields';
import { ancestorsOf, contentOf } from './model';
import { StepStatusBadge, TypeMark, useFormatDurationMs, useReason } from './parts';

export const isTestableStep = (step: Step) =>
  step.type === 'query' || step.type === 'condition' || step.type === 'page' || step.type === 'ai';

function defaultMockTrigger(trigger: Trigger): Record<string, unknown> {
  if (trigger.type === 'manual') {
    const inputs = Object.fromEntries((trigger.inputs ?? []).map(name => [name, '']));
    return { type: 'manual', by: 'operator', inputs };
  }
  if (trigger.type === 'incident') {
    return {
      type: 'incident',
      event: trigger.events?.[0] ?? 'created',
      incident: {
        id: 1,
        title: 'High error rate',
        severity: trigger.severities?.[0] ?? 'P1',
        status: 'open',
        service: trigger.services?.[0] ?? 'api',
        description: '',
      },
    };
  }
  return { type: 'schedule' };
}

function extractDryRunSnapshot(step: Step, result: TestStepResponse | null): PageSnapshot | null {
  if (step.type !== 'page' || !result || result.status !== 'succeeded') return null;
  if (!result.output || typeof result.output !== 'object' || Array.isArray(result.output)) return null;
  const obj = result.output as Record<string, unknown>;
  if (obj.snapshot && typeof obj.snapshot === 'object' && !Array.isArray(obj.snapshot)) {
    return obj.snapshot as PageSnapshot;
  }
  return null;
}

function JsonBox({ title, value }: { title: string; value: unknown }) {
  const { t } = useTranslation('workflows');
  const empty = value === undefined || value === null;
  const text = typeof value === 'string' ? value : JSON.stringify(value, null, 2) ?? '';
  return (
    <section className="flex flex-col gap-1.5">
      <div className="flex items-center justify-between gap-2">
        <h4 className="m-0 text-xs font-semibold text-muted">{title}</h4>
        {!empty && <CopyButton text={text} label={t('detail.copy', { what: title })} showText={false} />}
      </div>
      {empty ? (
        <p className="m-0 rounded-lg border border-dashed border-line px-3 py-2 text-xs text-dim">—</p>
      ) : (
        <pre className="m-0 max-h-[280px] overflow-auto overscroll-contain whitespace-pre-wrap break-words rounded-lg border border-line bg-code-bg px-3 py-2.5 font-mono text-xs leading-5 text-code-fg">
          {text}
        </pre>
      )}
    </section>
  );
}

interface TestStepDrawerProps {
  open: boolean;
  step: Step | null;
  definition: Definition;
  testCache: Record<string, CachedStepTest>;
  onCacheResult: (stepId: string, response: TestStepResponse) => void;
  onClose: () => void;
}

export function TestStepDrawer({ open, step, definition, testCache, onCacheResult, onClose }: TestStepDrawerProps) {
  const { t } = useTranslation('workflows');
  const testStep = useTestStep();
  const reason = useReason();
  const formatMs = useFormatDurationMs();

  const [triggerOpen, setTriggerOpen] = useState(false);
  const [triggerText, setTriggerText] = useState(() => JSON.stringify(defaultMockTrigger(definition.trigger), null, 2));
  const [triggerError, setTriggerError] = useState<string | null>(null);
  const [result, setResult] = useState<TestStepResponse | null>(null);
  const active = useRef(0);
  const key = step && open ? JSON.stringify([step.id, contentOf(definition)]) : null;
  const [resultKey, setResultKey] = useState<string | null>(key);
  const [pageViewTab, setPageViewTab] = useState<'preview' | 'json'>('preview');

  // Do not attach an in-flight result to a later draft, even when it reuses the same ID.
  useLayoutEffect(() => { active.current++; }, [key]);
  if (resultKey !== key) {
    setResultKey(key);
  }
  if (key !== null && resultKey !== key) {
    setResult(null);
    setPageViewTab('preview');
    setTriggerText(JSON.stringify(defaultMockTrigger(definition.trigger), null, 2));
    setTriggerError(null);
  }

  const upstreamIds = useMemo(
    () => (step ? ancestorsOf(definition.edges, step.id) : []),
    [definition.edges, step],
  );
  const stepById = useMemo(
    () => new Map(definition.steps.map(s => [s.id, s])),
    [definition.steps],
  );

  const cachedUpstreams = upstreamIds.filter(id => Boolean(testCache[id]));
  const missingUpstreams = upstreamIds.filter(id => !testCache[id]);

  const runDryTest = () => {
    if (!step) return;
    let triggerPayload: unknown = undefined;
    if (triggerText.trim()) {
      try {
        triggerPayload = JSON.parse(triggerText);
        setTriggerError(null);
      } catch {
        setTriggerError(t('issue.bad_json'));
        setTriggerOpen(true);
        return;
      }
    }
    const upstream_outputs: Record<string, TestUpstreamOutput> = {};
    for (const id of upstreamIds) {
      const cached = testCache[id];
      if (cached) {
        upstream_outputs[id] = {
          status: cached.status,
          output: cached.output,
          ...(cached.error ? { error: cached.error } : {}),
        };
      }
    }
    const request = ++active.current;
    testStep.mutate(
      {
        step,
        trigger: triggerPayload,
        upstream_outputs: Object.keys(upstream_outputs).length > 0 ? upstream_outputs : undefined,
        definition,
      },
      {
        onSuccess: response => {
          if (request !== active.current) return;
          setResult(response);
          onCacheResult(step.id, response);
        },
      },
    );
  };

  const snapshot = step ? extractDryRunSnapshot(step, result) : null;
  const statusValue = (result?.status ?? 'pending') as StepStatus;
  const pageIssues =
    result?.reason_code === 'page_invalid' && Array.isArray(result.reason_params?.issues)
      ? (result.reason_params.issues as { at?: string; code?: string; hint?: string }[])
      : [];

  return (
    <Drawer
      open={open && Boolean(step)}
      onClose={onClose}
      width="w-[min(720px,100vw)]"
      title={
        step ? (
          <span className="inline-flex items-center gap-2">
            <TypeMark type={step.type} size="sm" />
            <span className="truncate">{t('testStep.title', { name: step.name || t(`type.${step.type}`) })}</span>
          </span>
        ) : t('testStep.button')
      }
      meta={
        step ? (
          <span className="flex flex-wrap items-center gap-2 text-xs text-muted">
            <span>{t('testStep.readOnlyNote')}</span>
            <code className="rounded bg-panel-2 px-1.5 font-mono text-[11px]">{step.id}</code>
          </span>
        ) : undefined
      }
      actions={
        <Button size="sm" variant="primary" disabled={!step || testStep.isPending} onClick={runDryTest}>
          {testStep.isPending ? <Spinner size={12} /> : <Play size={13} aria-hidden />}
          <span>{testStep.isPending ? t('testStep.running') : t('testStep.runNow')}</span>
        </Button>
      }
    >
      {step && (
        <div className="flex flex-col gap-4 p-4 sm:p-5">
          {/* Upstream context status */}
          {upstreamIds.length > 0 && (
            <div className="rounded-lg border border-line bg-bg/40 p-3 text-xs">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <span className="font-semibold text-muted">{t('testStep.upstreamContext')}</span>
                <span className="font-mono text-[11px] tabular-nums text-dim">
                  {t('testStep.cachedCount', { cached: cachedUpstreams.length, total: upstreamIds.length })}
                </span>
              </div>
              <div className="mt-2 flex flex-wrap gap-1.5">
                {upstreamIds.map(id => {
                  const upStep = stepById.get(id);
                  const cached = testCache[id];
                  return (
                    <Badge key={id} tone={cached ? 'ok' : 'neutral'}>
                      <span className="inline-flex items-center gap-1">
                        {cached && <CheckCircle2 size={11} aria-hidden />}
                        <span>{upStep?.name || id}</span>
                        {cached && cached.schema_paths.length > 0 && (
                          <span className="font-mono text-[10px] opacity-80">({cached.schema_paths.length})</span>
                        )}
                      </span>
                    </Badge>
                  );
                })}
              </div>
              {missingUpstreams.length > 0 && (
                <p className="m-0 mt-2 text-[11px] text-dim">{t('testStep.upstreamHint')}</p>
              )}
            </div>
          )}

          {/* Optional trigger mock payload */}
          <div className="rounded-lg border border-line bg-bg/40 p-3">
            <button
              type="button"
              aria-expanded={triggerOpen}
              onClick={() => setTriggerOpen(v => !v)}
              className="motion-fast flex items-center gap-1 text-xs font-semibold text-muted transition-colors hover:text-fg"
            >
              <ChevronRight size={13} aria-hidden className={cx('motion-fast transition-transform', triggerOpen && 'rotate-90')} />
              {t('testStep.mockTrigger')}
            </button>
            <Expand open={triggerOpen}>
              <div className="mt-2.5 flex flex-col gap-1.5">
                <Textarea
                  rows={5}
                  spellCheck={false}
                  aria-label={t('testStep.mockTrigger')}
                  value={triggerText}
                  onChange={e => { active.current++; setResult(null); setTriggerText(e.target.value); if (triggerError) setTriggerError(null); }}
                  className="font-mono text-xs leading-5"
                />
                {triggerError && <p role="alert" className="m-0 text-xs text-bad-text">{triggerError}</p>}
              </div>
            </Expand>
          </div>

          {testStep.isError && (
            <div role="alert" className="ui-reveal flex items-start gap-2 rounded-lg border border-bad-line bg-bad-soft px-3 py-2.5 text-[13px] text-bad-text">
              <AlertCircle size={15} aria-hidden className="mt-0.5 shrink-0" />
              <span>{testStep.error.message}</span>
            </div>
          )}

          {result && (
            <div className="ui-reveal flex flex-col gap-4">
              <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-line bg-panel-2/40 px-3 py-2">
                <div className="flex items-center gap-2">
                  <StepStatusBadge status={statusValue} />
                  <span className="font-mono text-xs tabular-nums text-muted">
                    {formatMs(result.duration_ms)}
                  </span>
                </div>
                {result.schema_paths.length > 0 && (
                  <span className="inline-flex items-center gap-1 rounded bg-accent-soft px-2 py-0.5 text-[11px] font-medium text-accent-text">
                    <Sparkles size={11} aria-hidden />
                    {t('testStep.schemaCached', { count: result.schema_paths.length })}
                  </span>
                )}
              </div>

              {result.reason_code && (
                <div className="rounded-lg border border-bad-line bg-bad-soft px-3 py-2 text-[13px] text-bad-text">
                  <p className="m-0">{reason(result.reason_code, result.reason_params ?? null)}</p>
                  {pageIssues.length > 0 && (
                    <ul className="m-0 mt-1.5 flex list-disc flex-col gap-0.5 pl-4 text-xs">
                      {pageIssues.map((iss, idx) => (
                        <li key={idx}>
                          {iss.at && <span className="mr-1 font-mono text-[11px] opacity-85">{iss.at}:</span>}
                          <span>{t(`issue.${iss.code ?? ''}`, { defaultValue: iss.hint || iss.code || '' })}</span>
                        </li>
                      ))}
                    </ul>
                  )}
                </div>
              )}

              {snapshot && (
                <section className="flex flex-col gap-2.5">
                  <div className="flex items-center justify-between gap-2">
                    <h4 className="m-0 text-xs font-semibold text-muted">{t('testStep.pagePreview')}</h4>
                    <Segmented<'preview' | 'json'>
                      label={t('testStep.pagePreview')}
                      value={pageViewTab}
                      onChange={setPageViewTab}
                      options={[
                        { value: 'preview', label: <span className="inline-flex items-center gap-1"><Eye size={12} aria-hidden />{t('testStep.tabPreview')}</span> },
                        { value: 'json', label: <span className="inline-flex items-center gap-1"><Code2 size={12} aria-hidden />{t('testStep.tabJson')}</span> },
                      ]}
                    />
                  </div>
                  {pageViewTab === 'preview' ? (
                    <div className="max-h-[440px] overflow-auto overscroll-contain rounded-xl border border-line bg-bg p-3">
                      <PageView snapshot={snapshot} preview />
                    </div>
                  ) : (
                    <JsonBox title={t('detail.output')} value={result.output} />
                  )}
                </section>
              )}

              <JsonBox title={t('testStep.resolvedInput')} value={result.input} />
              {!snapshot && <JsonBox title={t('detail.output')} value={result.output} />}

              {result.schema_paths.length > 0 && (
                <section className="flex flex-col gap-1.5">
                  <h4 className="m-0 text-xs font-semibold text-muted">{t('testStep.schemaPathsTitle')}</h4>
                  <div className="max-h-48 overflow-y-auto overscroll-contain rounded-lg border border-line bg-bg/40 p-1.5">
                    <ul className="m-0 flex list-none flex-col gap-0.5 p-0">
                      {result.schema_paths.slice(0, 25).map(sp => (
                        <li key={sp.path} className="flex items-center justify-between gap-2 rounded px-2 py-1 text-xs">
                          <code className="min-w-0 truncate font-mono text-[11px] text-code-fg">{sp.path}</code>
                          <span className="flex shrink-0 items-center gap-1.5">
                            <span className="max-w-[160px] truncate font-mono text-[11px] text-dim">{sp.sample}</span>
                            <span className="rounded bg-panel-2 px-1 py-px font-mono text-[10px] text-muted">{sp.type}</span>
                          </span>
                        </li>
                      ))}
                    </ul>
                  </div>
                </section>
              )}
            </div>
          )}

          {!result && !testStep.isPending && !testStep.isError && (
            <div className="rounded-xl border border-dashed border-line-strong px-4 py-8 text-center text-xs text-muted">
              {t('testStep.emptyHint')}
            </div>
          )}
        </div>
      )}
    </Drawer>
  );
}
