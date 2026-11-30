import { Play } from 'lucide-react';
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useNavigate } from 'react-router';
import {
  Ago,
  Badge,
  Button,
  EmptyState,
  Table,
  TBody,
  Td,
  Th,
  THead,
  ToggleChips,
  Tr,
} from '../../ui';
import { useTimezone } from '../incidents/time';
import { SkeletonRows } from '../mcp/parts';
import { useChangeRuns, type RunStatus } from './runsApi';
import { formatRunVersions } from './runsModel';
import { RunStatusBadge } from './runsParts';

type RunFilter = 'all' | RunStatus;

const runStatusFilters: RunFilter[] = [
  'all',
  'ready',
  'running',
  'paused',
  'unknown',
  'failed',
  'succeeded',
  'rolling_back',
  'manual',
  'precheck_failed',
  'cancelled',
];

export function ChangeRunListTab({ revisionId = 0 }: { revisionId?: number }) {
  const { t } = useTranslation('changeRuns');
  const { t: tc } = useTranslation('common');
  const navigate = useNavigate();
  const timezone = useTimezone();
  const [status, setStatus] = useState<RunFilter>('all');

  const list = useChangeRuns({
    status: status === 'all' ? '' : status,
    revisionId,
  });

  const items = list.data?.items ?? [];

  return (
    <div className="flex flex-col gap-3">
      <div className="px-4 pt-3">
        <ToggleChips<RunFilter>
          single
          aria-label={t('list.columns.status')}
          value={[status]}
          options={runStatusFilters.map(item => ({
            value: item,
            label: item === 'all' ? t('list.all') : t(`status.${item}`),
          }))}
          onChange={([picked]) => setStatus(picked ?? 'all')}
        />
      </div>

      {list.isPending && <SkeletonRows rows={5} />}
      {list.isError && !list.data && (
        <EmptyState
          tone="bad"
          title={t('list.loadFailed')}
          action={
            <Button size="sm" onClick={() => void list.refetch()}>
              {tc('retry')}
            </Button>
          }
        >
          {list.error.message}
        </EmptyState>
      )}
      {list.data && items.length === 0 && (
        <EmptyState icon={<Play size={18} strokeWidth={1.8} />} title={t('list.empty')} />
      )}
      {items.length > 0 && (
        <div className={`motion-fast transition-opacity ${list.isPlaceholderData ? 'opacity-60' : ''}`}>
          <Table className="min-w-[880px]">
            <THead>
              <Tr>
                <Th>{t('list.columns.skill')}</Th>
                <Th>{t('list.columns.versions')}</Th>
                <Th>{t('list.columns.hosts')}</Th>
                <Th>{t('list.columns.mode')}</Th>
                <Th>{t('list.columns.requester')}</Th>
                <Th>{t('list.columns.created')}</Th>
                <Th>{t('list.columns.status')}</Th>
                <Th className="text-right">{t('list.waitingColumn')}</Th>
              </Tr>
            </THead>
            <TBody>
              {items.map(item => (
                <Tr
                  key={item.id}
                  onClick={() => void navigate(`/change-skills/runs/${item.id}`)}
                  className="motion-fast h-[58px] transition-colors"
                >
                  <Td className="max-w-[260px]">
                    <div className="flex flex-wrap items-center gap-1.5">
                      <span className="truncate font-medium text-fg">{item.skill_name}</span>
                      <Badge tone="neutral">v{item.revision}</Badge>
                      {item.component && (
                        <span className="font-mono text-xs text-dim">{item.component}</span>
                      )}
                    </div>
                  </Td>
                  <Td className="whitespace-nowrap font-mono text-xs text-muted">
                    {formatRunVersions(item.from_version, item.to_version) || '—'}
                  </Td>
                  <Td className="whitespace-nowrap tabular-nums text-fg">{item.hosts}</Td>
                  <Td className="whitespace-nowrap">
                    <Badge tone={item.mode === 'group' ? 'info' : 'neutral'}>
                      {t(`mode.${item.mode}`, { defaultValue: item.mode })}
                    </Badge>
                  </Td>
                  <Td className="whitespace-nowrap text-fg">{item.requested_by || '—'}</Td>
                  <Td className="whitespace-nowrap">
                    <Ago at={item.created_at} timezone={timezone} />
                  </Td>
                  <Td className="whitespace-nowrap">
                    <RunStatusBadge status={item.status} />
                  </Td>
                  <Td className="whitespace-nowrap text-right">
                    {item.waiting > 0 ? (
                      <Badge tone="warn">{t('list.waiting', { count: item.waiting })}</Badge>
                    ) : (
                      <span className="text-dim">—</span>
                    )}
                  </Td>
                </Tr>
              ))}
            </TBody>
          </Table>
        </div>
      )}
    </div>
  );
}
