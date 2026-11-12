import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { useMe, useSystemInfo } from '../../lib/session';
import { Button, EmptyState, InfoTip, Panel, toast, WarningBanner } from '../../ui';
import { useCreateEnrollmentToken, useDevices } from './api';
import { formatAt } from './format';

/** Enrollment of new machines: the install command with a one-time token, and a count of what is already enrolled. */
export function EdgeSection() {
  const { t } = useTranslation('devices');
  const { t: common } = useTranslation('common');
  const me = useMe();
  const info = useSystemInfo();
  const devices = useDevices();
  const create = useCreateEnrollmentToken();
  const [copyFailed, setCopyFailed] = useState(false);
  const isAdmin = me.data?.role === 'admin';
  // The token lives in the mutation result only: never in the URL, storage or logs.
  const issued = create.data;
  const origin = window.location.origin;
  const insecure = window.location.protocol === 'http:';
  const command = `curl -fsSL ${origin}/api/v1/devices/edge/install.sh | sudo sh -s -- --server ${origin} --token ${issued?.token ?? t('edge.tokenPlaceholder')}${insecure ? ' --insecure' : ''}`;

  const copyCommand = async () => {
    try {
      await navigator.clipboard.writeText(command);
      setCopyFailed(false);
      toast({ title: t('edge.copied'), tone: 'ok' });
    } catch {
      setCopyFailed(true);
    }
  };
  const generate = () => {
    setCopyFailed(false);
    create.mutate();
  };

  const online = devices.data?.items.filter(device => device.status === 'online').length ?? 0;

  return (
    <div className="flex flex-col gap-4">
      <Panel title={<span className="inline-flex items-center gap-1">{t('edge.enrollTitle')}<InfoTip>{t('edge.requirement')}</InfoTip></span>}>
        <div className="flex flex-col gap-3 px-4 py-3.5">
          {insecure && <WarningBanner title={t('edge.insecureTitle')}>{t('edge.insecureBody')}</WarningBanner>}
          <pre tabIndex={0} aria-label={t('edge.commandLabel')} className="whitespace-pre-wrap break-all rounded-lg border border-line bg-code-bg px-3 py-2.5 font-mono text-xs leading-5 text-code-fg">{command}</pre>
          {issued && (
            <p role="status" className="ui-reveal text-[13px] leading-5">{t('edge.tokenNote', { time: formatAt(issued.expires_at, info.data?.site.timezone) })}</p>
          )}
          {copyFailed && <p role="alert" className="text-[13px] text-warn">{t('edge.copyFailed')}</p>}
          {create.isError && <p role="alert" className="text-[13px] text-bad">{create.error.message}</p>}
          {me.data && !isAdmin && <p className="text-[13px] text-muted">{t('edge.adminOnly')}</p>}
          {isAdmin && (
            <div className="flex flex-wrap gap-2">
              <Button variant="primary" disabled={create.isPending} onClick={generate}>{create.isPending ? t('edge.generating') : issued ? t('edge.regenerate') : t('edge.generate')}</Button>
              {issued && <Button onClick={() => void copyCommand()}>{t('edge.copy')}</Button>}
            </div>
          )}
        </div>
      </Panel>

      <Panel title={t('edge.enrolledTitle')} actions={<Link to="/devices" className="motion-fast text-[13px] font-semibold text-accent-fg transition-colors hover:text-accent-text">{t('edge.viewAll')}</Link>}>
        {devices.isPending && (
          <div role="status" aria-label={common('loading')} className="p-4">
            <span aria-hidden className="ui-skeleton block h-5 w-40 rounded-md" />
          </div>
        )}
        {devices.isError && !devices.data && (
          <EmptyState tone="bad" title={t('list.loadFailed', { reason: devices.error.message })} action={<Button onClick={() => void devices.refetch()}>{t('list.retry')}</Button>} />
        )}
        {devices.data && <p className="px-4 py-3.5 text-[13px]">{t('edge.summary', { count: devices.data.total, online })}</p>}
      </Panel>
    </div>
  );
}
