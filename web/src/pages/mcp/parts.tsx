import { useTranslation } from 'react-i18next';
import { formatNumber } from '../../lib/format';
import { Badge, Tooltip } from '../../ui';
import type { McpServer } from './api';
import { statusOf } from './server';

/** How many of a service's tools write; the exact meaning is on hover. */
export function WriteCount({ count }: { count: number }) {
  const { t } = useTranslation('mcp');
  return (
    <Tooltip content={t('writeCountLabel', { count })}>
      <span tabIndex={0} className="inline-flex rounded-md"><Badge tone="warn">{t('writeCount', { count: formatNumber(count) })}</Badge></span>
    </Tooltip>
  );
}

/** The connection status of a service; a failed one shows its last error on hover. */
export function ServerStatus({ server }: { server: McpServer }) {
  const { t } = useTranslation('mcp', { keyPrefix: 'status' });
  const status = statusOf(server);
  const badge = <Badge tone={status.tone}>{t(status.key)}</Badge>;
  if (server.status !== 'failed' || !server.last_error) return badge;
  return <Tooltip content={server.last_error}><span tabIndex={0} className="inline-flex rounded-md">{badge}</span></Tooltip>;
}
