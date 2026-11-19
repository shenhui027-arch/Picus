import { useQueryClient } from '@tanstack/react-query';
import { RotateCw } from 'lucide-react';
import { useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { ApiError } from '../../lib/api';
import { Ago, Badge, Button, Drawer, IconButton, Spinner, toast, Tooltip } from '../../ui';
import { useCanOperate } from '../actions/parts';
import { BlockError } from '../devices/blocks';
import { Dot, HomePanel, panelLink, Quiet, SkeletonRows } from '../home/parts';
import { useTimezone } from '../incidents/time';
import {
  useDeviceCoverage, useFindings, useOverview, useScan,
  type LevelCounts as Counts,
} from './api';
import { CoveragePanel } from './CoveragePanel';
import { detailText, LevelCounts, levelTone, scanTone, useRuleText } from './parts';

const emptyCounts: Counts = { critical: 0, high: 0, medium: 0, low: 0 };
const panelNamespaces = [
  'security',
  'hostRulesSecurity',
  'hostRulesFault',
  'hostRulesAnomaly',
  'hostRulesMalware',
  'devices',
  'ui',
];

export function HostSecurityPanel({ deviceId, online }: { deviceId: number; online: boolean }) {
  const { t } = useTranslation(panelNamespaces);
  const client = useQueryClient();
  const canOperate = useCanOperate();
  const ruleText = useRuleText();
  const timezone = useTimezone();
  const coverage = useDeviceCoverage(deviceId);
  const findings = useFindings({ deviceId, status: 'open', limit: 5, offset: 0 });
  const overview = useOverview();
  const scan = useScan();
  const [coverageOpen, setCoverageOpen] = useState(false);

  const wasScanning = useRef(false);
  useEffect(() => {
    const scanning = Boolean(coverage.data?.scanning);
    if (wasScanning.current && !scanning) {
      void client.invalidateQueries({ queryKey: ['host-security'] });
    }
    wasScanning.current = scanning;
  }, [coverage.data?.scanning, client]);

  const hostOverview = overview.data?.devices.find(item => item.device_id === deviceId);
  const counts = useMemo<Counts>(() => {
    if (hostOverview) return hostOverview.open;
    if (!findings.data) return emptyCounts;
    const next: Counts = { critical: 0, high: 0, medium: 0, low: 0 };
    for (const item of findings.data.items ?? []) next[item.level] += 1;
    return next;
  }, [hostOverview, findings.data]);

  const initialLoading = !findings.data && !coverage.data && (findings.isPending || coverage.isPending);
  const failed = (findings.isError && !findings.data) || (coverage.isError && !coverage.data);

  const dev = coverage.data;
  const offline = !online;
  const overviewDisabled = overview.data?.enabled === false;
  const scanning = Boolean(dev?.scanning) || scan.isPending;
  const scanDisabled = !canOperate || scanning || offline || overviewDisabled;

  const scanLabel = !canOperate
    ? t('readOnly')
    : offline
      ? t('panel.offlineCannotScan')
      : overviewDisabled
        ? t('disabled')
        : scanning
          ? t('coverage.scanning')
          : t('coverage.scanNow');

  const triggerScan = () => {
    scan.mutate(
      { device_ids: [deviceId] },
      {
        onSuccess: () => toast({ title: t('coverage.scanStarted'), tone: 'ok' }),
        onError: err => toast({ title: err.message, tone: err instanceof ApiError && err.status === 409 ? 'warn' : 'bad' }),
      },
    );
  };

  const statusNote = useMemo(() => {
    if (!dev || dev.status === 'ok') return '';
    if (dev.status === 'edge_outdated') return t('panel.edgeOutdated');
    if (dev.status === 'failed' && dev.detail) return `${t('scan.failed')} · ${detailText(dev.detail, t)}`;
    return t(`scan.${dev.status}`);
  }, [dev, t]);

  const items = findings.data?.items ?? [];
  const total = findings.data?.total ?? 0;

  const drawerScanButton = (
    <Button size="sm" disabled={scanDisabled} onClick={triggerScan}>
      {scanning ? <Spinner size={13} /> : <RotateCw size={13} aria-hidden />}
      {t('coverage.scanNow')}
    </Button>
  );

  return (
    <>
      <HomePanel
        title={t('panel.title')}
        action={
          <div className="flex items-center gap-2.5">
            <IconButton label={scanLabel} disabled={scanDisabled} onClick={triggerScan}>
              {scanning ? <Spinner size={14} /> : <RotateCw size={14} aria-hidden />}
            </IconButton>
            <button
              type="button"
              onClick={() => setCoverageOpen(true)}
              className={panelLink}
            >
              {t('panel.coverage')}
            </button>
            <Link to={`/security?device=${deviceId}`} className={panelLink}>{t('panel.viewAll')}</Link>
          </div>
        }
      >
        {initialLoading ? (
          <SkeletonRows rows={2} lead />
        ) : failed ? (
          <BlockError
            message={(findings.error ?? coverage.error)!.message}
            onRetry={() => {
              void findings.refetch();
              void coverage.refetch();
              void overview.refetch();
            }}
          />
        ) : (
          <div className="flex flex-col">
            <div className="border-b border-panel-2 px-4 py-2.5">
              <LevelCounts counts={counts} />
              {statusNote && <p className="m-0 mt-1.5 text-xs text-muted">{statusNote}</p>}
            </div>

            {findings.isPending && !findings.data ? (
              <SkeletonRows rows={2} />
            ) : items.length === 0 ? (
              <Quiet>{t('panel.clean')}</Quiet>
            ) : (
              <>
                <ul className="m-0 flex list-none flex-col divide-y divide-panel-2/70 p-0">
                  {items.map(item => (
                    <li
                      key={item.id}
                      className="motion-fast relative flex items-center gap-2.5 px-4 py-2.5 transition-colors hover:bg-panel-2/60 has-[:focus-visible]:bg-panel-2 has-[:focus-visible]:shadow-[inset_0_0_0_1.5px_var(--color-accent-fg)]"
                    >
                      <Dot tone={levelTone[item.level]} />
                      <Link
                        to={`/security?device=${deviceId}&finding=${item.id}`}
                        data-quiet-focus
                        className="min-w-0 flex-1 truncate text-[13px] font-medium text-fg after:absolute after:inset-0"
                      >
                        {ruleText(item.rule_id, item.category).title}
                      </Link>
                      <Ago
                        at={item.last_seen_at}
                        timezone={timezone}
                        className="relative z-10 shrink-0 whitespace-nowrap text-xs tabular-nums text-dim"
                      />
                    </li>
                  ))}
                </ul>
                {total > items.length && (
                  <div className="border-t border-panel-2/70 px-4 py-2">
                    <Link
                      to={`/security?device=${deviceId}`}
                      className="motion-fast rounded text-xs font-medium text-accent-fg transition-colors hover:text-accent-text"
                    >
                      {t('panel.more', { count: total - items.length })}
                    </Link>
                  </div>
                )}
              </>
            )}
          </div>
        )}
      </HomePanel>

      <Drawer
        open={coverageOpen}
        onClose={() => setCoverageOpen(false)}
        width="w-[min(720px,100vw)]"
        title={t('coverage.title')}
        meta={dev && (
          <span className="flex flex-wrap items-center gap-x-2 gap-y-1 text-[13px]">
            <span className="font-mono text-fg">{dev.device_name}</span>
            {dev.detail ? (
              <Tooltip content={detailText(dev.detail, t)}>
                <span tabIndex={0} className="inline-flex cursor-help rounded outline-offset-2">
                  <Badge tone={scanTone[dev.status]}>{t(`scan.${dev.status}`)}</Badge>
                </span>
              </Tooltip>
            ) : (
              <Badge tone={scanTone[dev.status]}>{t(`scan.${dev.status}`)}</Badge>
            )}
            {dev.scanned_at ? (
              <span className="inline-flex items-center gap-1 text-xs text-muted">
                {t('coverage.lastScan')}
                <Ago at={dev.scanned_at} timezone={timezone} className="whitespace-nowrap tabular-nums text-fg" />
              </span>
            ) : (
              <span className="text-xs text-dim">{t('coverage.neverScanned')}</span>
            )}
            {dev.root && (
              <Tooltip content={t('coverage.rootHint', { root: dev.root })}>
                <span tabIndex={0} className="rounded bg-panel-2 px-1.5 py-0.5 font-mono text-xs text-muted outline-offset-2">
                  {dev.root}
                </span>
              </Tooltip>
            )}
          </span>
        )}
        actions={
          !canOperate || offline || overviewDisabled ? (
            <Tooltip content={scanLabel}>
              <span tabIndex={0} className="inline-flex rounded-lg [&>button]:pointer-events-none">{drawerScanButton}</span>
            </Tooltip>
          ) : (
            drawerScanButton
          )
        }
      >
        {coverageOpen && <CoveragePanel key={deviceId} deviceId={deviceId} />}
      </Drawer>
    </>
  );
}
