import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useSystemInfo } from '../../lib/session';
import { Button, ConfirmDialog, EmptyState, Panel, Table, TBody, Td, Th, THead, toast, Tr } from '../../ui';
import { usePendingTokens, useRevokeEnrollmentToken, type PendingToken } from './api';
import { formatAt } from './format';

/** The tokens that can still enroll a machine, each revocable. Shown to admins only, and only while there are any. */
export function EnrollmentTokens({ onRevoked }: { onRevoked?: (id: number) => void }) {
  const { t } = useTranslation('devices', { keyPrefix: 'edge.tokens' });
  const { t: td } = useTranslation('devices');
  const info = useSystemInfo();
  const tokens = usePendingTokens(true);
  const revoke = useRevokeEnrollmentToken();
  const [target, setTarget] = useState<PendingToken | null>(null);
  const timezone = info.data?.site.timezone;
  const items = tokens.data?.items ?? [];

  if (tokens.isError && !tokens.data) {
    return (
      <Panel title={t('title')}>
        <EmptyState tone="bad" title={t('loadFailed', { reason: tokens.error.message })} action={<Button size="sm" onClick={() => void tokens.refetch()}>{td('list.retry')}</Button>} />
      </Panel>
    );
  }
  if (items.length === 0) return null;

  return (
    <Panel title={t('title')}>
      <div className="overflow-x-auto">
        <Table aria-label={t('label')} className="min-w-[560px]">
          <THead>
            <tr>
              <Th>{t('createdBy')}</Th>
              <Th>{t('createdAt')}</Th>
              <Th>{t('used')}</Th>
              <Th>{t('expiresAt')}</Th>
              <Th><span className="sr-only">{t('revoke')}</span></Th>
            </tr>
          </THead>
          <TBody>
            {items.map(item => (
              <Tr key={item.id}>
                <Td>{item.created_by}</Td>
                <Td className="whitespace-nowrap text-xs text-muted">{formatAt(item.created_at, timezone)}</Td>
                <Td className="tabular-nums">{item.uses} / {item.max_uses}</Td>
                <Td className="whitespace-nowrap text-xs text-muted">{formatAt(item.expires_at, timezone)}</Td>
                <Td className="text-right"><Button size="sm" variant="danger" onClick={() => { revoke.reset(); setTarget(item); }}>{t('revoke')}</Button></Td>
              </Tr>
            ))}
          </TBody>
        </Table>
      </div>
      <ConfirmDialog
        open={target !== null}
        onOpenChange={open => { if (!open && !revoke.isPending) setTarget(null); }}
        title={t('revokeTitle')}
        confirm={revoke.isPending ? t('revokePending') : t('revokeConfirm')}
        pending={revoke.isPending}
        onConfirm={() => {
          if (!target) return;
          const id = target.id;
          revoke.mutate(id, { onSuccess: () => { setTarget(null); onRevoked?.(id); toast({ title: t('revoked'), tone: 'ok' }); } });
        }}
      >
        {t('revokeConsequence')}
        {revoke.isError && <span role="alert" className="mt-2 block text-bad">{revoke.error.message}</span>}
      </ConfirmDialog>
    </Panel>
  );
}
