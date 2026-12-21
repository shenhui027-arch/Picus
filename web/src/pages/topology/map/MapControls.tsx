import { useTranslation } from 'react-i18next';
import { Maximize2, Minus, Plus, SlidersHorizontal } from 'lucide-react';
import { Popover, PopoverContent, PopoverTrigger, Tooltip } from '../../../ui';
import type { MapView } from './api';
import { HostLegend } from './HostLegend';

const legendClasses = {
  arch: 'max-h-[var(--radix-popover-content-available-height)] w-[256px] overflow-y-auto p-3 text-xs',
  deploy: 'max-h-[min(70dvh,var(--radix-popover-content-available-height))] w-[256px] overflow-y-auto overscroll-contain p-3',
  flow: 'max-h-[min(70dvh,var(--radix-popover-content-available-height))] w-[264px] overflow-y-auto overscroll-contain p-3',
};

export function MapLegend({ view, hosts }: { view: keyof typeof legendClasses; hosts: MapView['hosts'] }) {
  const { t } = useTranslation('topology');
  return (
    <Popover>
      <PopoverTrigger asChild>
        <button
          type="button"
          className="motion-fast inline-flex h-8 items-center gap-1.5 rounded-lg border border-line-strong bg-panel px-2.5 text-xs text-muted transition-colors hover:text-fg data-[state=open]:bg-panel-2 data-[state=open]:text-fg"
        >
          <SlidersHorizontal size={13} aria-hidden />
          <span>{t('legend.title')}</span>
        </button>
      </PopoverTrigger>
      <PopoverContent align="end" side="top" className={legendClasses[view]}>
        <div className="mb-2 grid grid-cols-2 gap-1.5 text-xs text-muted">
          <span className="inline-flex items-center gap-1.5"><span aria-hidden className="flow-dot-ok" />{t('legend.healthOk')}</span>
          <span className="inline-flex items-center gap-1.5"><span aria-hidden className="flow-dot-warn" />{t('legend.healthWarn')}</span>
          <span className="inline-flex items-center gap-1.5"><span aria-hidden className="flow-dot-bad" />{t('legend.healthBad')}</span>
          <span className="inline-flex items-center gap-1.5"><span aria-hidden className="flow-dot-unknown" />{t('map.legendUnknown')}</span>
        </div>
        <div className="mb-2 h-px bg-line" />
        {view === 'deploy' ? (
          <>
            <div className="mb-2 flex items-center gap-2 text-xs text-muted">
              <span aria-hidden className="h-3.5 w-[3px] shrink-0 rounded-r bg-ok" />
              <span>{t('deploy.legendHostHealth')}</span>
            </div>
            <div className="mb-2 h-px bg-line" />
          </>
        ) : (
          <>
            <ul className="m-0 flex list-none flex-col gap-1.5 p-0 text-xs text-muted">
              <li className="flex items-center gap-2.5">
                <svg aria-hidden width="28" height="10"><line x1="1" y1="5" x2="27" y2="5" stroke="var(--color-topo-edge)" strokeWidth="1.6" /></svg>
                <span>{t('map.legendSync')}</span>
              </li>
              <li className="flex items-center gap-2.5">
                <svg aria-hidden width="28" height="10"><line x1="1" y1="5" x2="27" y2="5" stroke="var(--color-topo-edge)" strokeWidth="1.6" strokeDasharray="8 4" /></svg>
                <span>{t('map.legendAsync')}</span>
              </li>
              <li className="flex items-center gap-2.5">
                <svg aria-hidden width="28" height="10"><line x1="1" y1="5" x2="27" y2="5" stroke="var(--color-topo-edge-weak)" strokeWidth="1.4" strokeDasharray="2 4" /></svg>
                <span>{t('map.legendTcp')}</span>
              </li>
              {view === 'arch' ? (
                <li className="flex items-center gap-2.5">
                  <span className="inline-flex w-[28px] justify-center font-mono text-[10px] font-semibold text-muted">×N</span>
                  <span>{t('arch.legendInstances')}</span>
                </li>
              ) : (
                <li className="flex items-center gap-2.5">
                  <span className="inline-flex w-[28px] justify-center font-mono text-[11px] font-semibold text-muted">◀ 5</span>
                  <span>{t('map.legendHub')}</span>
                </li>
              )}
            </ul>
            <div className="my-2 h-px bg-line" />
          </>
        )}
        <div className={view === 'arch'
          ? 'mb-2 grid grid-cols-2 gap-1.5 text-xs text-muted'
          : 'grid grid-cols-2 gap-1.5 text-xs text-muted not-last:mb-2'}>
          {([
            ['access', 'access'],
            ['app', 'app'],
            ['mw', 'middleware'],
            ['data', 'data'],
          ] as const).map(([tone, rowKey]) => (
            <span key={tone} className="inline-flex items-center gap-1.5">
              <span
                aria-hidden
                className="size-2.5 shrink-0 rounded-[3px] border-[1.5px]"
                style={{
                  borderColor: `var(--color-topo-tier-${tone}-fg)`,
                  backgroundColor: `var(--color-topo-tier-${tone}-soft)`,
                }}
              />
              <span>{t(`arch.tiers.${rowKey}`)}</span>
            </span>
          ))}
        </div>
        <HostLegend hosts={hosts} />
      </PopoverContent>
    </Popover>
  );
}

export function MapZoom({ onZoomOut, onFit, onZoomIn }: {
  onZoomOut: () => void;
  onFit: () => void;
  onZoomIn: () => void;
}) {
  const { t } = useTranslation('topology');
  return (
    <div className="flex h-8 overflow-hidden rounded-lg border border-line-strong bg-panel">
      <Tooltip content={t('canvas.zoomOut')}>
        <button
          type="button"
          aria-label={t('canvas.zoomOut')}
          onClick={onZoomOut}
          className="motion-fast grid h-full w-8 place-items-center border-r border-line text-fg transition-colors hover:bg-panel-2"
        >
          <Minus size={14} aria-hidden />
        </button>
      </Tooltip>
      <Tooltip content={t('canvas.fit')}>
        <button
          type="button"
          aria-label={t('canvas.fit')}
          onClick={onFit}
          className="motion-fast grid h-full w-8 place-items-center border-r border-line text-fg transition-colors hover:bg-panel-2"
        >
          <Maximize2 size={13} aria-hidden />
        </button>
      </Tooltip>
      <Tooltip content={t('canvas.zoomIn')}>
        <button
          type="button"
          aria-label={t('canvas.zoomIn')}
          onClick={onZoomIn}
          className="motion-fast grid h-full w-8 place-items-center text-fg transition-colors hover:bg-panel-2"
        >
          <Plus size={14} aria-hidden />
        </button>
      </Tooltip>
    </div>
  );
}
