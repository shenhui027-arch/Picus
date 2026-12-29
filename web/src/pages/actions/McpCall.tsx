import { useTranslation } from 'react-i18next';
import { SectionTitle } from './parts';
import type { McpCall } from './api';

/** The arguments as they will be sent, formatted, never folded or cut; only the service's own credentials are hidden, and marked as such. */
export function McpArguments({ call, className = '' }: { call: Pick<McpCall, 'arguments'>; className?: string }) {
  const { t } = useTranslation('actions', { keyPrefix: 'mcp' });
  if (call.arguments === null || call.arguments === undefined) {
    return <p className="m-0 rounded-lg border border-dashed border-line px-3 py-2 text-[13px] text-dim">{t('argsHidden')}</p>;
  }
  const text = JSON.stringify(call.arguments, null, 2);
  return (
    <>
    <pre
      tabIndex={0} aria-label={t('arguments')}
      className={`m-0 max-h-[420px] overflow-auto rounded-lg border border-line bg-code-bg px-3.5 py-3 font-mono text-xs leading-5 whitespace-pre text-code-fg ${className}`}
    >
      {text}
    </pre>
    {text.includes('[service credential]') && <p className="m-0 mt-1.5 text-xs leading-[18px] text-muted">{t('credentialHidden')}</p>}
    </>
  );
}

/** What an approver is asked to allow: which service and tool (as the service describes it), and every argument. */
export function McpCallBlock({ call }: { call: McpCall }) {
  const { t } = useTranslation('actions', { keyPrefix: 'mcp' });
  return (
    <section className="flex flex-col gap-3">
      <div>
        <SectionTitle>{t('call')}</SectionTitle>
        <div className="rounded-lg border border-line px-3.5 py-3">
          <p className="m-0 flex flex-wrap items-baseline gap-x-2 text-[13px] leading-5">
            <span className="text-muted">{call.server}</span>
            <span aria-hidden className="text-dim">/</span>
            <span className="break-all font-mono font-medium text-fg">{call.tool}</span>
          </p>
          {call.description.trim() && <p className="m-0 mt-1.5 whitespace-pre-line break-words text-[13px] leading-[22px] text-muted">{call.description.trim()}</p>}
        </div>
      </div>
      <div>
        <SectionTitle>{t('arguments')}</SectionTitle>
        <McpArguments call={call} />
      </div>
    </section>
  );
}
