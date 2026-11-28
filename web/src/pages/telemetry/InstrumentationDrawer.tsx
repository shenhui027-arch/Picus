import { Check, ChevronRight, Copy, Download, Plug } from 'lucide-react';
import { useEffect, useId, useRef, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { copyToClipboard } from '../../lib/clipboard';
import { formatNumber } from '../../lib/format';
import { Badge, Button, Drawer, EmptyState, IconButton, Segmented, ToggleChips, Tooltip } from '../../ui';
import { cx } from '../../ui/cx';
import { Expand } from '../mcp/parts';
import { errorMessage } from './common';
import {
  buildObiDockerCommand,
  buildObiSystemdUnit,
  buildSdkSnippet,
  obiConfigPath,
  obiStatusMeta,
  obiTarballName,
  sdkLanguages,
  useInstrumentation,
  type InstrumentationHost,
  type InstrumentationResult,
  type SdkLanguage,
} from './instrumentationApi';

type Mode = 'sdk' | 'obi';
type RunMode = 'systemd' | 'docker';

function CopySnippetButton({
  text,
  label,
  iconOnly = false,
}: {
  text: string;
  label: string;
  iconOnly?: boolean;
}) {
  const { t } = useTranslation('telemetry');
  const [state, setState] = useState<'idle' | 'done' | 'failed'>('idle');
  const timer = useRef<number>(undefined);

  useEffect(() => () => window.clearTimeout(timer.current), []);

  async function copy() {
    setState((await copyToClipboard(text)) ? 'done' : 'failed');
    window.clearTimeout(timer.current);
    timer.current = window.setTimeout(() => setState('idle'), 1800);
  }

  const icon = (
    <span key={state} className="ui-swap grid place-items-center">
      {state === 'done' ? <Check size={13} aria-hidden className="text-ok" /> : <Copy size={13} aria-hidden />}
    </span>
  );
  const statusLabel =
    state === 'done'
      ? t('instrumentation.copied')
      : state === 'failed'
        ? t('instrumentation.copyFailed')
        : label;

  if (iconOnly) {
    return (
      <IconButton label={statusLabel} onClick={() => void copy()}>
        {icon}
      </IconButton>
    );
  }

  return (
    <Button size="sm" aria-label={label} onClick={() => void copy()}>
      {icon}
      <span>{state === 'idle' ? t('instrumentation.copy') : statusLabel}</span>
    </Button>
  );
}

function downloadTextFile(content: string, filename: string) {
  const blob = new Blob([content], { type: 'application/yaml;charset=utf-8' });
  const url = URL.createObjectURL(blob);
  const link = document.createElement('a');
  link.href = url;
  link.download = filename;
  link.click();
  window.setTimeout(() => URL.revokeObjectURL(url), 60_000);
}

function CodeBlock({
  title,
  actions,
  code,
  copyLabel,
}: {
  title: ReactNode;
  actions?: ReactNode;
  code: string;
  copyLabel: string;
}) {
  return (
    <div className="overflow-hidden rounded-lg border border-line bg-code-bg">
      <div className="flex flex-wrap items-center gap-2 border-b border-panel-2 px-3 py-2">
        <div className="min-w-0 flex-1 text-xs font-medium text-muted">{title}</div>
        <div className="flex shrink-0 items-center gap-1.5">
          {actions}
          <CopySnippetButton text={code} label={copyLabel} />
        </div>
      </div>
      <pre className="ui-scroll max-h-64 overflow-auto whitespace-pre px-3 py-2.5 font-mono text-xs leading-5 text-code-fg">
        {code}
      </pre>
    </div>
  );
}

function HostStatusBadge({ host }: { host: InstrumentationHost }) {
  const { t } = useTranslation('telemetry');
  const meta = obiStatusMeta(host);
  const label =
    host.obi === 'unsupported' && meta.reasonKey
      ? `${t(meta.labelKey)} · ${t(meta.reasonKey)}`
      : t(meta.labelKey, meta.labelParams ?? {});
  const badge = <Badge tone={meta.tone}>{label}</Badge>;
  if (!meta.tooltipKey) return badge;
  return (
    <Tooltip content={t(meta.tooltipKey)}>
      <span tabIndex={0} className="inline-flex cursor-help rounded outline-offset-2">
        {badge}
      </span>
    </Tooltip>
  );
}

function SdkSection({
  endpoint,
  onSwitchToObi,
}: {
  endpoint: string;
  onSwitchToObi: () => void;
}) {
  const { t } = useTranslation('telemetry');
  const [lang, setLang] = useState<SdkLanguage>('java');
  const snippet = buildSdkSnippet(lang, endpoint, t('instrumentation.sdk.servicePlaceholder'));

  return (
    <div className="ui-swap flex flex-col gap-3">
      <ToggleChips
        single
        aria-label={t('instrumentation.sdk.languageLabel')}
        value={[lang]}
        onChange={([next]) => {
          if (next) setLang(next);
        }}
        options={sdkLanguages.map(id => ({
          value: id,
          label: t(`instrumentation.sdk.languages.${id}`),
        }))}
      />
      <CodeBlock
        title={t('instrumentation.sdk.blockTitle', {
          language: t(`instrumentation.sdk.languages.${lang}`),
        })}
        code={snippet}
        copyLabel={t('instrumentation.copy')}
      />
      {lang === 'go' && (
        <p className="ui-reveal text-xs leading-5 text-muted">
          {t('instrumentation.sdk.goNote')}{' '}
          <button
            type="button"
            onClick={onSwitchToObi}
            className="motion-fast font-medium text-accent-fg transition-colors hover:text-accent-text"
          >
            {t('instrumentation.modes.obi')}
          </button>
        </p>
      )}
    </div>
  );
}

function HostRow({
  host,
  endpoint,
  expanded,
  onToggle,
}: {
  host: InstrumentationHost;
  endpoint: string;
  expanded: boolean;
  onToggle: () => void;
}) {
  const { t } = useTranslation('telemetry');
  const [runMode, setRunMode] = useState<RunMode>('systemd');
  const panelId = useId();
  const meta = obiStatusMeta(host);
  const apps = host.apps ?? [];
  const specs = [host.kernel, host.arch].filter(Boolean).join(' · ');
  const runSnippet =
    runMode === 'systemd' ? buildObiSystemdUnit(endpoint) : buildObiDockerCommand(endpoint);

  return (
    <li>
      <div
        onClick={onToggle}
        className={cx(
          'motion-fast flex cursor-pointer items-center gap-2 px-3 py-2.5 transition-colors hover:bg-panel-2/60',
          expanded && 'bg-panel-2/40',
        )}
      >
        <button
          type="button"
          aria-expanded={expanded}
          aria-controls={panelId}
          aria-label={t('instrumentation.obi.toggleHost', { name: host.name })}
          onClick={event => {
            event.stopPropagation();
            onToggle();
          }}
          className="motion-fast grid size-5 shrink-0 place-items-center rounded text-muted transition-colors hover:text-fg"
        >
          <ChevronRight
            size={14}
            aria-hidden
            className={cx('motion-base transition-transform', expanded && 'rotate-90')}
          />
        </button>
        <Link
          to={`/devices/hosts/${host.device_id}`}
          onClick={event => event.stopPropagation()}
          className="motion-fast min-w-0 truncate font-mono text-[13px] font-medium text-fg transition-colors hover:text-accent-fg"
        >
          {host.name}
        </Link>
        <span className="shrink-0 text-xs tabular-nums text-dim">
          {t('instrumentation.obi.appsCount', { count: apps.length })}
        </span>
        <span className="ml-auto shrink-0" onClick={event => event.stopPropagation()}>
          <HostStatusBadge host={host} />
        </span>
      </div>

      <Expand open={expanded} id={panelId}>
        <div className="flex flex-col gap-3 border-t border-panel-2 bg-bg/50 px-4 py-3">
          {(specs || apps.length > 0) && (
            <div className="flex flex-wrap items-center gap-2 text-xs text-dim">
              {specs && <span className="font-mono">{specs}</span>}
              {apps.length > 0 && (
                <div className="flex flex-wrap items-center gap-1.5">
                  {apps.map(app => (
                    <span
                      key={`${app.process}-${app.ports.join(',')}`}
                      className="rounded border border-line bg-panel px-1.5 py-px font-mono text-[11px] text-muted"
                    >
                      {app.process}
                      {app.ports.length > 0 ? ` :${app.ports.map(p => formatNumber(p)).join(', :')}` : ''}
                    </span>
                  ))}
                </div>
              )}
            </div>
          )}

          {!meta.deployable ? (
            <p className="text-xs leading-5 text-muted">
              {meta.reasonKey ? t(meta.reasonKey) : t(meta.labelKey)}
            </p>
          ) : !host.obi_config ? (
            <p className="text-xs leading-5 text-muted">{t('instrumentation.obi.noHostApps')}</p>
          ) : (
            <>
              <CodeBlock
                title={<span className="font-mono text-fg">{obiConfigPath}</span>}
                code={host.obi_config}
                copyLabel={t('instrumentation.copy')}
                actions={
                  <Button
                    size="sm"
                    onClick={() => downloadTextFile(host.obi_config, 'obi.yaml')}
                  >
                    <Download size={13} aria-hidden />
                    <span>{t('instrumentation.obi.download')}</span>
                  </Button>
                }
              />

              <CodeBlock
                title={
                  <div className="flex flex-wrap items-center gap-2">
                    <span>{t('instrumentation.obi.runTitle')}</span>
                    <ToggleChips
                      single
                      aria-label={t('instrumentation.obi.runModeLabel')}
                      value={[runMode]}
                      onChange={([next]) => {
                        if (next) setRunMode(next);
                      }}
                      options={[
                        { value: 'systemd', label: t('instrumentation.obi.systemd') },
                        { value: 'docker', label: t('instrumentation.obi.docker') },
                      ]}
                    />
                    {runMode === 'systemd' && (
                      <span className="font-mono text-[11px] text-dim">/etc/systemd/system/obi.service</span>
                    )}
                  </div>
                }
                code={runSnippet}
                copyLabel={t('instrumentation.copy')}
              />

              <p className="text-xs leading-5 text-dim">
                {t('instrumentation.obi.offlineHint', { file: obiTarballName(host.arch) })}
              </p>
            </>
          )}
        </div>
      </Expand>
    </li>
  );
}

function ObiSection({ data }: { data: InstrumentationResult }) {
  const { t } = useTranslation('telemetry');
  const [selectedId, setSelectedId] = useState<number | null>(null);
  const hosts = data.hosts ?? [];

  if (hosts.length === 0) {
    return <EmptyState compact title={t('instrumentation.obi.noHosts')} />;
  }

  const anyApps = hosts.some(host => (host.apps ?? []).length > 0);

  return (
    <div className="ui-swap flex flex-col gap-3">
      {!anyApps && (
        <p className="rounded-lg border border-line bg-bg/50 px-3 py-2 text-xs leading-5 text-muted">
          {t('instrumentation.obi.noApps')}
        </p>
      )}
      <ul className="divide-y divide-panel-2 overflow-hidden rounded-lg border border-line bg-bg/40">
        {hosts.map(host => (
          <HostRow
            key={host.device_id}
            host={host}
            endpoint={data.endpoint.url}
            expanded={selectedId === host.device_id}
            onToggle={() =>
              setSelectedId(current => (current === host.device_id ? null : host.device_id))
            }
          />
        ))}
      </ul>
    </div>
  );
}

export function InstrumentationDrawer({
  open,
  onClose,
}: {
  open: boolean;
  onClose: () => void;
}) {
  const { t } = useTranslation('telemetry');
  const { t: common } = useTranslation('common');
  const [mode, setMode] = useState<Mode>('sdk');
  const query = useInstrumentation(open);
  const endpoint = query.data?.endpoint;

  const headerMeta = endpoint ? (
    <div className="flex flex-col gap-1.5">
      <div className="flex items-center gap-2 rounded-lg border border-line bg-code-bg py-1 pl-2.5 pr-1">
        <span className="shrink-0 text-xs text-dim">{t('instrumentation.endpoint.label')}</span>
        <code className="min-w-0 flex-1 truncate font-mono text-xs text-code-fg" title={endpoint.url}>
          {endpoint.url}
        </code>
        <CopySnippetButton
          text={endpoint.url}
          label={t('instrumentation.endpoint.copy')}
          iconOnly
        />
      </div>
      {!endpoint.configured && (
        <p className="text-xs leading-4 text-dim">{t('instrumentation.endpoint.bundledHint')}</p>
      )}
    </div>
  ) : undefined;

  return (
    <Drawer
      open={open}
      onClose={onClose}
      width="w-[min(640px,100vw)]"
      title={t('instrumentation.title')}
      meta={headerMeta}
    >
      {query.isPending ? (
        <div role="status" aria-label={common('loading')} className="flex flex-col gap-3 p-5">
          <div className="ui-skeleton h-8 w-52 rounded-lg" />
          <div className="ui-skeleton h-36 rounded-lg" />
          <div className="ui-skeleton h-24 rounded-lg" />
        </div>
      ) : query.isError && !query.data ? (
        <EmptyState
          compact
          tone="bad"
          title={errorMessage(query.error)}
          action={
            <Button size="sm" onClick={() => void query.refetch()}>
              {t('common.retry')}
            </Button>
          }
        />
      ) : (
        query.data && (
          <div className="flex flex-col gap-4 px-5 py-4">
            <Segmented
              value={mode}
              onChange={setMode}
              label={t('instrumentation.modes.label')}
              className="bg-bg"
              options={[
                { value: 'sdk', label: t('instrumentation.modes.sdk') },
                { value: 'obi', label: t('instrumentation.modes.obi') },
              ]}
            />
            {mode === 'sdk' ? (
              <SdkSection
                endpoint={query.data.endpoint.url}
                onSwitchToObi={() => setMode('obi')}
              />
            ) : (
              <ObiSection data={query.data} />
            )}
          </div>
        )
      )}
    </Drawer>
  );
}

/** The services page's entry into trace instrumentation: button + drawer. */
export function InstrumentationButton() {
  const { t } = useTranslation('telemetry');
  const [open, setOpen] = useState(false);

  return (
    <>
      <Button variant="ghost" size="sm" onClick={() => setOpen(true)}>
        <Plug size={13} aria-hidden />
        {t('instrumentation.action')}
      </Button>
      <InstrumentationDrawer open={open} onClose={() => setOpen(false)} />
    </>
  );
}
