import { ChevronRight } from 'lucide-react';
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Expand, Input, Segmented, Switch } from '../../ui';
import type { JoinMode, OnErrorPolicy, Step } from './api';
import { Row } from './fields';
import { limits } from './model';

interface StepReliabilitySectionProps {
  step: Step;
  incomingCount: number;
  error: (field: string) => string | undefined;
  disabled?: boolean;
  onChange: (step: Step) => void;
}

/**
 * Step reliability controls:
 * - Non-propose / non-wait steps: bounded automatic retry (`max_attempts` 1..3, `backoff_seconds` 1..60)
 *   and `on_error` policy (`fail` vs `continue`).
 * - Steps with >= 2 incoming edges (or already set to `any`): `join_mode` (`all` vs `any`).
 */
export function StepReliabilitySection({ step, incomingCount, error, disabled, onChange }: StepReliabilitySectionProps) {
  const { t } = useTranslation('workflows');
  const allowsRetryAndOnError = step.type !== 'propose' && step.type !== 'wait';
  const showJoinMode = incomingCount >= 2 || step.join_mode === 'any';

  const hasConfigured = Boolean(step.retry) || step.on_error === 'continue' || step.join_mode === 'any';
  const hasError = Boolean(error('retry') || error('on_error') || error('join_mode'));
  const [unfolded, setUnfolded] = useState(hasConfigured || showJoinMode);
  const open = unfolded || hasError;

  if (!allowsRetryAndOnError && !showJoinMode) return null;

  const retryEnabled = Boolean(step.retry);
  const onErrorValue: 'fail' | 'continue' = step.on_error === 'continue' ? 'continue' : 'fail';
  const joinModeValue: 'all' | 'any' = step.join_mode === 'any' ? 'any' : 'all';

  return (
    <div className="flex flex-col rounded-lg border border-line bg-bg/40 p-3">
      <button
        type="button"
        aria-expanded={open}
        onClick={() => setUnfolded(!open)}
        className="motion-fast flex items-center justify-between gap-2 text-left text-xs font-semibold text-muted transition-colors hover:text-fg"
      >
        <span className="inline-flex items-center gap-1">
          <ChevronRight size={13} aria-hidden className={`motion-fast transition-transform ${open ? 'rotate-90' : ''}`} />
          {t('reliability.title')}
        </span>
        {hasConfigured && (
          <span className="font-mono text-[11px] font-normal text-accent-text">
            {[
              step.retry ? t('reliability.retryBadge', { count: step.retry.max_attempts }) : null,
              step.on_error === 'continue' ? t('reliability.continueBadge') : null,
              step.join_mode === 'any' ? t('reliability.joinAnyBadge') : null,
            ].filter(Boolean).join(' · ')}
          </span>
        )}
      </button>

      <Expand open={open}>
        <div className="flex flex-col gap-3.5 pt-3">
          {allowsRetryAndOnError && (
            <>
              <div className="flex items-center justify-between gap-2">
                <div className="min-w-0">
                  <p className="m-0 text-[13px] font-medium text-fg">{t('reliability.retry')}</p>
                  <p className="m-0 text-[11px] text-dim">{t('reliability.retryTip')}</p>
                </div>
                <Switch
                  checked={retryEnabled}
                  disabled={disabled}
                  aria-label={t('reliability.retry')}
                  onCheckedChange={checked =>
                    onChange({
                      ...step,
                      retry: checked ? { max_attempts: 2, backoff_seconds: 5 } : undefined,
                    } as Step)
                  }
                />
              </div>

              {retryEnabled && step.retry && (
                <div className="grid grid-cols-2 gap-2.5 rounded-md border border-panel-2 bg-panel/60 p-2.5">
                  <Row label={t('reliability.maxAttempts')} error={error('retry.max_attempts') ?? error('retry')}>
                    {control => (
                      <Input
                        {...control}
                        type="number"
                        inputMode="numeric"
                        min={1}
                        max={limits.retryMaxAttempts}
                        disabled={disabled}
                        className="tabular-nums"
                        value={Number.isNaN(step.retry!.max_attempts) ? '' : String(step.retry!.max_attempts)}
                        onChange={event => {
                          const raw = event.target.value;
                          const max_attempts = raw === '' ? Number.NaN : Math.floor(Number(raw));
                          onChange({ ...step, retry: { ...step.retry!, max_attempts } } as Step);
                        }}
                      />
                    )}
                  </Row>
                  <Row label={t('reliability.backoffSeconds')} error={error('retry.backoff_seconds')}>
                    {control => (
                      <Input
                        {...control}
                        type="number"
                        inputMode="numeric"
                        min={1}
                        max={limits.retryMaxBackoff}
                        disabled={disabled}
                        className="tabular-nums"
                        value={Number.isNaN(step.retry!.backoff_seconds) ? '' : String(step.retry!.backoff_seconds)}
                        onChange={event => {
                          const raw = event.target.value;
                          const backoff_seconds = raw === '' ? Number.NaN : Math.floor(Number(raw));
                          onChange({ ...step, retry: { ...step.retry!, backoff_seconds } } as Step);
                        }}
                      />
                    )}
                  </Row>
                </div>
              )}

              <Row
                label={t('reliability.onError')}
                tip={t('reliability.onErrorTip', { example: `{{ steps.${step.id}.status }}` })}
                error={error('on_error')}
              >
                {() => (
                  <Segmented<'fail' | 'continue'>
                    label={t('reliability.onError')}
                    value={onErrorValue}
                    onChange={val => {
                      if (disabled) return;
                      const on_error: OnErrorPolicy = val === 'continue' ? 'continue' : '';
                      onChange({ ...step, on_error } as Step);
                    }}
                    options={[
                      { value: 'fail', label: t('reliability.onErrorFail') },
                      { value: 'continue', label: t('reliability.onErrorContinue') },
                    ]}
                  />
                )}
              </Row>
            </>
          )}

          {showJoinMode && (
            <Row label={t('reliability.joinMode')} tip={t('reliability.joinModeTip')} error={error('join_mode')}>
              {() => (
                <Segmented<'all' | 'any'>
                  label={t('reliability.joinMode')}
                  value={joinModeValue}
                  onChange={val => {
                    if (disabled) return;
                    const join_mode: JoinMode = val === 'any' ? 'any' : '';
                    onChange({ ...step, join_mode } as Step);
                  }}
                  options={[
                    { value: 'all', label: t('reliability.joinAll') },
                    { value: 'any', label: t('reliability.joinAny') },
                  ]}
                />
              )}
            </Row>
          )}
        </div>
      </Expand>
    </div>
  );
}
