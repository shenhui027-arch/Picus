import { useEffect, useId, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Button, Dialog, DialogContent, DialogFooter, Switch, toast } from '../../../ui';
import type { MapView } from './api';
import {
  archExportPages,
  archToPng,
  archToSvg,
  buildDrawioDiagramXml,
  type ArchExportOptions,
} from './archExport';
import { buildArchModel, layoutArch } from './archModel';

function buildArchFilename(
  prefix: string,
  scope: string,
  ext: 'svg' | 'png' | 'drawio',
  suffix?: string,
  date = new Date(),
): string {
  const yyyy = date.getFullYear();
  const mm = String(date.getMonth() + 1).padStart(2, '0');
  const dd = String(date.getDate()).padStart(2, '0');
  const clean = [scope, suffix]
    .filter(Boolean)
    .join('-')
    .replace(/[\\/:*?"<>|\u0000-\u001f]+/g, '-')
    .replace(/\s+/g, '-')
    .replace(/-+/g, '-')
    .replace(/^-|-$/g, '')
    .slice(0, 48);
  return `${prefix}-${clean || 'global'}-${yyyy}-${mm}-${dd}.${ext}`;
}

function triggerDownload(blob: Blob, filename: string): void {
  const url = URL.createObjectURL(blob);
  const link = document.createElement('a');
  link.href = url;
  link.download = filename;
  document.body.appendChild(link);
  link.click();
  link.remove();
  window.setTimeout(() => URL.revokeObjectURL(url), 1000);
}

function formatNowLabel(): string {
  const d = new Date();
  const yyyy = d.getFullYear();
  const mm = String(d.getMonth() + 1).padStart(2, '0');
  const dd = String(d.getDate()).padStart(2, '0');
  const hh = String(d.getHours()).padStart(2, '0');
  const mi = String(d.getMinutes()).padStart(2, '0');
  return `${yyyy}-${mm}-${dd} ${hh}:${mi}`;
}

export function ArchExportDialog({
  open,
  onOpenChange,
  map,
  selectedSystem,
  scopeLabel,
  initialStatus,
  initialProtocols,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  map: MapView;
  selectedSystem: string;
  scopeLabel: string;
  initialStatus: boolean;
  initialProtocols: boolean;
}) {
  const { t } = useTranslation('topology');
  const statusId = useId();
  const expandId = useId();
  const protoId = useId();

  const [format, setFormat] = useState<'svg' | 'png' | 'drawio'>('png');
  const [theme, setTheme] = useState<'light' | 'dark'>('light');
  const [ratio, setRatio] = useState<'16:9' | '4:3' | 'content'>('16:9');
  const [showStatus, setShowStatus] = useState(initialStatus);
  const [expandMembers, setExpandMembers] = useState(false);
  const [showProtocols, setShowProtocols] = useState(true);
  const [exporting, setExporting] = useState(false);

  useEffect(() => {
    if (open) {
      setShowStatus(initialStatus);
      setShowProtocols(initialProtocols || true);
    }
  }, [open, initialStatus, initialProtocols]);

  const previewPages = useMemo(() => {
    if (!open) return [];
    const expandedSet = expandMembers
      ? new Set(map.systems.map(s => s.id))
      : new Set<string>();
    const model = buildArchModel(map, {
      system: selectedSystem,
      expanded: expandedSet,
      showStatus,
      showProtocols,
    });
    return archExportPages(layoutArch(model));
  }, [open, map, selectedSystem, expandMembers, showStatus, showProtocols]);

  const handleExport = async () => {
    if (exporting) return;
    setExporting(true);
    try {
      const options: ArchExportOptions = {
        format,
        theme,
        ratio,
        showStatus,
        expandMembers,
        showProtocols,
        title: t('arch.exportTitle', { scope: scopeLabel }),
        scope: scopeLabel,
        dataTime: formatNowLabel(),
        source: t('arch.exportSource'),
      };
      const pages = previewPages.length > 0 ? previewPages : [];
      const prefix = t('arch.exportFilePrefix');

      if (format === 'drawio') {
        const diagrams = pages.map((page, idx) =>
          buildDrawioDiagramXml(
            page.arch,
            { ...options, scope: pages.length > 1 ? page.title : options.scope },
            `arch-${idx + 1}`,
            pages.length > 1 ? page.title : options.title,
          ),
        );
        const xml = `<?xml version="1.0" encoding="UTF-8"?><mxfile host="Picus" type="device">${diagrams.join('')}</mxfile>`;
        triggerDownload(
          new Blob([xml], { type: 'application/xml;charset=utf-8' }),
          buildArchFilename(prefix, scopeLabel, 'drawio'),
        );
        toast({ title: t('arch.exportSuccess', { format: 'draw.io' }), tone: 'ok' });
      } else if (format === 'svg') {
        for (let i = 0; i < pages.length; i += 1) {
          const page = pages[i];
          const pageOpts: ArchExportOptions = {
            ...options,
            title: pages.length > 1 ? `${options.title} · ${page.title}` : options.title,
            scope: pages.length > 1 ? page.title : options.scope,
          };
          const svg = archToSvg(page.arch, pageOpts);
          const suffix = pages.length > 1 ? page.title : undefined;
          triggerDownload(
            new Blob([svg], { type: 'image/svg+xml;charset=utf-8' }),
            buildArchFilename(prefix, scopeLabel, 'svg', suffix),
          );
        }
        toast({ title: t('arch.exportSuccess', { format: 'SVG' }), tone: 'ok' });
      } else {
        for (let i = 0; i < pages.length; i += 1) {
          const page = pages[i];
          const pageOpts: ArchExportOptions = {
            ...options,
            title: pages.length > 1 ? `${options.title} · ${page.title}` : options.title,
            scope: pages.length > 1 ? page.title : options.scope,
          };
          const png = await archToPng(page.arch, pageOpts);
          const suffix = pages.length > 1 ? page.title : undefined;
          triggerDownload(png, buildArchFilename(prefix, scopeLabel, 'png', suffix));
        }
        toast({ title: t('arch.exportSuccess', { format: 'PNG' }), tone: 'ok' });
      }
      onOpenChange(false);
    } catch {
      toast({ title: t('arch.exportFailed'), tone: 'bad' });
    } finally {
      setExporting(false);
    }
  };

  const segBtn = (active: boolean) =>
    `motion-fast flex-1 rounded-md px-2.5 py-1.5 text-xs font-medium transition-colors ${
      active
        ? 'bg-panel-2 text-fg shadow-[inset_0_0_0_1px_var(--color-line-strong)]'
        : 'text-muted hover:text-fg'
    }`;

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent size="sm" title={t('arch.exportPanelTitle')}>
        <div className="flex flex-col gap-3.5 text-[13px]">
          <div className="flex flex-col gap-1.5">
            <span className="text-xs font-medium text-muted">{t('arch.exportFormat')}</span>
            <div className="flex gap-1 rounded-lg border border-line bg-bg p-1">
              {(['png', 'svg', 'drawio'] as const).map(f => (
                <button key={f} type="button" onClick={() => setFormat(f)} className={segBtn(format === f)}>
                  {f === 'drawio' ? 'draw.io' : f.toUpperCase()}
                </button>
              ))}
            </div>
          </div>

          <div className="flex flex-col gap-1.5">
            <span className="text-xs font-medium text-muted">{t('arch.exportTheme')}</span>
            <div className="flex gap-1 rounded-lg border border-line bg-bg p-1">
              <button type="button" onClick={() => setTheme('light')} className={segBtn(theme === 'light')}>
                {t('arch.exportThemeLight')}
              </button>
              <button type="button" onClick={() => setTheme('dark')} className={segBtn(theme === 'dark')}>
                {t('arch.exportThemeDark')}
              </button>
            </div>
          </div>

          {format !== 'drawio' && (
            <div className="flex flex-col gap-1.5">
              <span className="text-xs font-medium text-muted">{t('arch.exportRatio')}</span>
              <div className="flex gap-1 rounded-lg border border-line bg-bg p-1">
                {(['16:9', '4:3', 'content'] as const).map(r => (
                  <button key={r} type="button" onClick={() => setRatio(r)} className={segBtn(ratio === r)}>
                    {r === 'content' ? t('arch.exportRatioContent') : r}
                  </button>
                ))}
              </div>
            </div>
          )}

          <div className="flex flex-col gap-2.5 border-t border-line pt-3">
            <span className="flex items-center justify-between gap-2">
              <label htmlFor={statusId} className="cursor-pointer select-none text-fg">
                {t('arch.showStatus')}
              </label>
              <Switch id={statusId} checked={showStatus} onCheckedChange={setShowStatus} />
            </span>
            <span className="flex items-center justify-between gap-2">
              <label htmlFor={expandId} className="cursor-pointer select-none text-fg">
                {t('arch.expandMembers')}
              </label>
              <Switch id={expandId} checked={expandMembers} onCheckedChange={setExpandMembers} />
            </span>
            <span className="flex items-center justify-between gap-2">
              <label htmlFor={protoId} className="cursor-pointer select-none text-fg">
                {t('arch.showProtocols')}
              </label>
              <Switch id={protoId} checked={showProtocols} onCheckedChange={setShowProtocols} />
            </span>
          </div>

          {previewPages.length > 1 && (
            <p className="m-0 rounded-lg border border-line bg-panel-2/60 px-3 py-2 text-xs text-muted">
              {t('arch.exportMultiPageHint', { count: previewPages.length })}
            </p>
          )}
        </div>

        <DialogFooter>
          <Button variant="secondary" onClick={() => onOpenChange(false)}>
            {t('panel.cancel')}
          </Button>
          <Button variant="primary" disabled={exporting} onClick={() => void handleExport()}>
            {t('arch.exportConfirm')}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
