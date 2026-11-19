import { useQueryClient } from '@tanstack/react-query';
import { ArrowUpRight, ChevronRight, Undo2 } from 'lucide-react';
import { Fragment, useEffect, useId, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { ApiError } from '../../lib/api';
import { formatNumber } from '../../lib/format';
import {
  Badge, Button, ConfirmDialog, EmptyState, IconButton, Table, TBody, Td, Th, THead, toast, Tooltip, Tr,
} from '../../ui';
import { cx } from '../../ui/cx';
import { useCanOperate } from '../actions/parts';
import { BlockError } from '../devices/blocks';
import { Expand, SkeletonRows } from '../mcp/parts';
import {
  categories, useBaseline, useDeleteBaseline, useDeviceCoverage,
  type BaselineEntry, type DeviceRule,
} from './api';
import { CategoryLabel, CheckStateBadge, formatActualMs, useRuleText } from './parts';

const stop = (event: { stopPropagation: () => void }) => event.stopPropagation();

function BaselineList({ deviceId, ruleId, canOperate }: { deviceId: number; ruleId: string; canOperate: boolean }) {
  const { t } = useTranslation('security');
  const client = useQueryClient();
  const baseline = useBaseline(deviceId, ruleId);
  const remove = useDeleteBaseline();
  const [revoking, setRevoking] = useState<BaselineEntry | null>(null);

  if (baseline.isPending) {
    return (
      <div role="status" aria-label={t('common:loading')} className="flex flex-col gap-2 px-4 py-3 pl-9">
        <span aria-hidden className="ui-skeleton h-3.5 w-56 rounded" />
        <span aria-hidden className="ui-skeleton h-3.5 w-40 rounded" />
      </div>
    );
  }
  if (baseline.isError) {
    return <BlockError message={baseline.error.message} onRetry={() => void baseline.refetch()} />;
  }
  const items = baseline.data.items ?? [];
  if (items.length === 0) {
    return <p className="m-0 px-4 py-2.5 pl-9 text-xs text-dim">—</p>;
  }
  return (
    <>
      <ul className="m-0 flex list-none flex-col divide-y divide-panel-2/70 p-0 pl-9 pr-4">
        {items.map(entry => {
          const revocable = entry.source === 'accepted' || entry.source === 'ignored';
          const tip = entry.note ? `${entry.summary}\n${entry.note}` : entry.summary;
          const badge = entry.source === 'accepted' ? (
            <Badge tone="accent">
              {entry.accepted_by ? t('baseline.sourceAcceptedBy', { user: entry.accepted_by }) : t('baseline.sourceAccepted')}
            </Badge>
          ) : entry.source === 'ignored' ? (
            <Badge tone="neutral">
              {entry.accepted_by ? t('baseline.sourceIgnoredBy', { user: entry.accepted_by }) : t('baseline.sourceIgnored')}
            </Badge>
          ) : (
            <Badge tone="neutral">{t('baseline.sourceAuto')}</Badge>
          );

          return (
            <li key={entry.id} className="flex min-h-9 items-center gap-2.5 py-1.5">
              <Tooltip content={<span className="whitespace-pre-wrap break-all font-mono">{tip}</span>}>
                <span tabIndex={0} className="min-w-0 flex-1 truncate rounded-sm font-mono text-xs text-fg outline-offset-2">
                  {entry.summary}
                </span>
              </Tooltip>
              {badge}
              {revocable && (
                <IconButton
                  tone="danger"
                  disabled={!canOperate || remove.isPending}
                  label={canOperate ? t('baseline.revoke') : t('readOnly')}
                  onClick={() => setRevoking(entry)}
                >
                  <Undo2 size={14} aria-hidden />
                </IconButton>
              )}
            </li>
          );
        })}
      </ul>

      <ConfirmDialog
        open={revoking !== null}
        onOpenChange={open => { if (!open && !remove.isPending) setRevoking(null); }}
        title={t('baseline.revokeTitle')}
        confirm={t('baseline.revokeConfirm')}
        pending={remove.isPending}
        onConfirm={() => {
          if (!revoking) return;
          remove.mutate(revoking.id, {
            onSuccess: () => {
              setRevoking(null);
              toast({ title: t('baseline.revoked'), tone: 'ok' });
            },
            onError: err => {
              if (err instanceof ApiError && err.status === 409) {
                setRevoking(null);
                toast({ title: err.message, tone: 'warn' });
                void client.invalidateQueries({ queryKey: ['host-security'] });
                return;
              }
              toast({ title: err.message, tone: 'bad' });
            },
          });
        }}
      >
        {t('baseline.revokeText')}
      </ConfirmDialog>
    </>
  );
}

function DeviceRuleRow({
  rule,
  deviceId,
  expanded,
  onToggle,
  canOperate,
}: {
  rule: DeviceRule;
  deviceId: number;
  expanded: boolean;
  onToggle: () => void;
  canOperate: boolean;
}) {
  const { t } = useTranslation('security');
  const ruleText = useRuleText();
  const panelId = useId();
  const isCovered = Boolean(rule.covered_by);
  const isDisabled = !isCovered && (rule.state === 'disabled' || !rule.enabled);
  const expandable = !isCovered && (rule.kind === 'inventory' || rule.baseline_count > 0);
  const hasScanned = !isCovered && rule.scanned_at !== null;
  const { title } = ruleText(rule.id, rule.category);

  return (
    <Fragment>
      <Tr
        onClick={expandable ? onToggle : undefined}
        aria-expanded={expandable ? expanded : undefined}
        aria-controls={expandable ? panelId : undefined}
        className={cx('motion-fast transition-colors', isDisabled && 'opacity-55', expandable && expanded && 'bg-panel-2/40')}
      >
        <Td>
          <span className="inline-flex items-center gap-2">
            {expandable ? (
              <ChevronRight size={14} aria-hidden className={cx('motion-base shrink-0 text-dim transition-transform', expanded && 'rotate-90')} />
            ) : (
              <span aria-hidden className="inline-block size-3.5 shrink-0" />
            )}
            <span className="font-medium text-fg">{title}</span>
            {rule.kind === 'inventory' && <Badge tone="neutral">{t('kind.inventory')}</Badge>}
          </span>
        </Td>
        <Td className="whitespace-nowrap">
          {isCovered ? (
            <Tooltip content={t('rules.coveredByTip', { rule: rule.covered_by })}>
              <Link
                to="/alert-rules"
                onClick={stop}
                onKeyDown={stop}
                className="motion-fast inline-flex items-center gap-0.5 rounded bg-info-soft px-1.5 text-xs font-semibold leading-5 text-info transition-opacity hover:opacity-85"
              >
                {t('coverage.coveredByAlert')}
                <ArrowUpRight size={11} aria-hidden />
              </Link>
            </Tooltip>
          ) : (
            <CheckStateBadge state={rule.state} detail={rule.detail} />
          )}
        </Td>
        <Td className="whitespace-nowrap">
          {!hasScanned ? (
            <span className="text-dim">—</span>
          ) : rule.truncated ? (
            <Tooltip content={t('coverage.truncatedHint')}>
              <span tabIndex={0} className="cursor-help rounded-sm tabular-nums text-warn underline decoration-dotted underline-offset-2">
                {formatNumber(rule.item_count)}+
              </span>
            </Tooltip>
          ) : (
            <span className="tabular-nums">{formatNumber(rule.item_count)}</span>
          )}
        </Td>
        <Td className="whitespace-nowrap">
          {isCovered ? (
            <span className="text-dim">—</span>
          ) : rule.kind === 'inventory' && !rule.baseline_ready ? (
            <span className="text-xs text-muted">{t('coverage.baselineBuilding')}</span>
          ) : rule.kind === 'inventory' || rule.baseline_count > 0 ? (
            <span className="tabular-nums">{formatNumber(rule.baseline_count)}</span>
          ) : (
            <span className="text-dim">—</span>
          )}
        </Td>
        <Td className="whitespace-nowrap text-right tabular-nums text-muted">
          {hasScanned && rule.duration_ms > 0 ? formatActualMs(rule.duration_ms) : <span className="text-dim">—</span>}
        </Td>
      </Tr>
      {expandable && (
        <tr className={expanded ? 'border-t border-panel-2 bg-bg/40' : 'border-0'}>
          <td colSpan={5} className="p-0">
            <Expand open={expanded} id={panelId}>
              <BaselineList deviceId={deviceId} ruleId={rule.id} canOperate={canOperate} />
            </Expand>
          </td>
        </tr>
      )}
    </Fragment>
  );
}

export function CoveragePanel({ deviceId }: { deviceId: number }) {
  const { t } = useTranslation('security');
  const client = useQueryClient();
  const canOperate = useCanOperate();
  const coverage = useDeviceCoverage(deviceId);
  const [expanded, setExpanded] = useState<string | null>(null);
  const wasScanning = useRef(false);

  useEffect(() => {
    const scanning = Boolean(coverage.data?.scanning);
    if (wasScanning.current && !scanning) {
      void client.invalidateQueries({ queryKey: ['host-security'] });
    }
    wasScanning.current = scanning;
  }, [coverage.data?.scanning, client]);

  const groups = useMemo(() => {
    const rules = coverage.data?.rules ?? [];
    return categories
      .map(cat => ({ category: cat, items: rules.filter(item => item.category === cat) }))
      .filter(group => group.items.length > 0);
  }, [coverage.data]);

  if (coverage.isPending) {
    return <div role="status" aria-label={t('common:loading')} className="px-5 py-4"><SkeletonRows rows={5} className="rounded-[10px] border border-line" /></div>;
  }

  if (coverage.isError && !coverage.data) {
    return (
      <EmptyState
        tone="bad"
        title={t('coverage.failed')}
        action={<Button size="sm" onClick={() => void coverage.refetch()}>{t('common:retry')}</Button>}
      >
        {coverage.error.message}
      </EmptyState>
    );
  }

  return (
    <div className="flex flex-col gap-4 px-5 py-4">
      {groups.map(group => (
        <section key={group.category} aria-label={t(`category.${group.category}`)} className="overflow-hidden rounded-[10px] border border-line">
          <div className="flex items-center justify-between border-b border-panel-2 bg-panel-2/40 px-4 py-2">
            <CategoryLabel category={group.category} className="text-[13px] font-semibold text-fg" />
            <span className="text-xs tabular-nums text-dim">{formatNumber(group.items.length)}</span>
          </div>
          <div className="overflow-x-auto">
            <Table className="min-w-[540px]">
              <THead>
                <Tr>
                  <Th>{t('coverage.columns.rule')}</Th>
                  <Th>{t('coverage.columns.state')}</Th>
                  <Th>{t('coverage.columns.items')}</Th>
                  <Th>{t('coverage.columns.baseline')}</Th>
                  <Th className="text-right">{t('coverage.columns.duration')}</Th>
                </Tr>
              </THead>
              <TBody>
                {group.items.map(rule => (
                  <DeviceRuleRow
                    key={rule.id}
                    rule={rule}
                    deviceId={deviceId}
                    expanded={expanded === rule.id}
                    onToggle={() => setExpanded(current => (current === rule.id ? null : rule.id))}
                    canOperate={canOperate}
                  />
                ))}
              </TBody>
            </Table>
          </div>
        </section>
      ))}
    </div>
  );
}
