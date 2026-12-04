import { useRef, useState, type FormEvent } from 'react';
import { ExternalLink, Globe, Lock, RotateCcw } from 'lucide-react';
import { Link } from 'react-router';
import { useTranslation } from 'react-i18next';
import { useIsAdmin, useTimezone } from '../../lib/session';
import {
  Badge,
  Button,
  CopyButton,
  Dialog,
  DialogContent,
  DialogFooter,
  Input,
  Popover,
  PopoverContent,
  PopoverTrigger,
  toast,
} from '../../ui';
import { Ago } from '../../ui/Time';
import { cx } from '../../ui/cx';
import { describeError, useRestorePage, useUpdateVisibility, type DeletedPageMemo } from './api';
import { usePageLabels } from './labels';
import type { PageSummary, PageVisibility } from './types';

function fullUrl(path: string): string {
  if (typeof window === 'undefined') return path;
  return `${window.location.origin}${path.startsWith('/') ? path : `/${path}`}`;
}

export function ShareDialog({
  page,
  version,
  open,
  onOpenChange,
}: {
  page: PageSummary;
  version?: number;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const { t } = useTranslation('reports');
  const { resolveLabel } = usePageLabels();
  const updateVis = useUpdateVisibility(page.id);
  const radioRefs = useRef<(HTMLButtonElement | null)[]>([]);
  const pageTitle = resolveLabel(page.title_key, page.title) || `#${page.id}`;
  const currentUrl = fullUrl(page.path || `/reports/${page.id}`);
  const pinnedVersion = version ?? page.current_version;
  const versionUrl = fullUrl(`/reports/${page.id}/v/${pinnedVersion}`);

  const handleVisibility = (next: PageVisibility) => {
    if (!page.can_manage_visibility || next === page.visibility || updateVis.isPending) return;
    updateVis.mutate(next, {
      onSuccess: () => {
        toast({ title: t(`share.updated.${next}`), tone: 'ok' });
      },
      onError: err => {
        toast({ title: describeError(err, t('share.updateFailed')), tone: 'bad' });
      },
    });
  };

  const options: { value: PageVisibility; icon: typeof Lock; title: string; hint: string }[] = [
    {
      value: 'private',
      icon: Lock,
      title: t('share.visibility.private'),
      hint: t('share.visibility.privateHint'),
    },
    {
      value: 'platform',
      icon: Globe,
      title: t('share.visibility.platform'),
      hint: t('share.visibility.platformHint'),
    },
  ];

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent
        title={t('share.title')}
        description={pageTitle}
        size="md"
      >
        <div className="space-y-4">
          <div className="space-y-2">
            <div className="flex items-center justify-between">
              <span className="text-xs font-medium text-muted">{t('share.visibilityLabel')}</span>
              {!page.can_manage_visibility && (
                <Badge tone="neutral">{t('share.readOnlyVisibility')}</Badge>
              )}
            </div>
            <div className="grid gap-2 sm:grid-cols-2" role="radiogroup" aria-label={t('share.visibilityLabel')}>
              {options.map((opt, idx) => {
                const Icon = opt.icon;
                const active = page.visibility === opt.value;
                return (
                  <button
                    key={opt.value}
                    ref={el => {
                      radioRefs.current[idx] = el;
                    }}
                    type="button"
                    role="radio"
                    aria-checked={active}
                    tabIndex={active ? 0 : -1}
                    disabled={!page.can_manage_visibility || updateVis.isPending}
                    onClick={() => handleVisibility(opt.value)}
                    onKeyDown={e => {
                      if (!['ArrowLeft', 'ArrowRight', 'ArrowUp', 'ArrowDown'].includes(e.key)) return;
                      e.preventDefault();
                      const nextIdx = (idx + (e.key === 'ArrowRight' || e.key === 'ArrowDown' ? 1 : -1) + options.length) % options.length;
                      handleVisibility(options[nextIdx].value);
                      radioRefs.current[nextIdx]?.focus();
                    }}
                    className={cx(
                      'flex flex-col items-start gap-1 rounded-[9px] border p-3 text-left transition-colors',
                      'focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent/50',
                      active
                        ? 'border-accent bg-accent-soft/50 text-fg'
                        : 'border-panel-2 bg-bg/60 text-muted hover:border-line-strong hover:text-fg',
                      !page.can_manage_visibility && 'cursor-default opacity-80',
                    )}
                  >
                    <span className="flex items-center gap-1.5 text-[12.5px] font-medium text-fg">
                      <Icon size={13} aria-hidden className={active ? 'text-accent-fg' : 'text-dim'} />
                      {opt.title}
                    </span>
                    <span className="text-[11px] leading-4 text-dim">{opt.hint}</span>
                  </button>
                );
              })}
            </div>
          </div>

          <div className="space-y-2.5 rounded-[9px] border border-panel-2 bg-bg/60 p-3">
            <div>
              <div className="mb-1 flex items-center justify-between gap-2 text-[11px] text-dim">
                <span>{t('share.latestLink')}</span>
                <span className="font-mono text-dim">{`v${page.current_version}`}</span>
              </div>
              <div className="flex items-center gap-2">
                <code className="min-w-0 flex-1 truncate rounded border border-panel-2 bg-panel px-2.5 py-1.5 font-mono text-[11.5px] text-fg">
                  {currentUrl}
                </code>
                <CopyButton text={currentUrl} label={t('share.copyLink')} showText />
              </div>
            </div>

            {pinnedVersion > 0 && (
              <div>
                <div className="mb-1 flex items-center justify-between gap-2 text-[11px] text-dim">
                  <span>{t('share.versionLink')}</span>
                  <span className="font-mono text-dim">{`v${pinnedVersion}`}</span>
                </div>
                <div className="flex items-center gap-2">
                  <code className="min-w-0 flex-1 truncate rounded border border-panel-2 bg-panel px-2.5 py-1.5 font-mono text-[11.5px] text-muted">
                    {versionUrl}
                  </code>
                  <CopyButton text={versionUrl} label={t('share.copyVersionLink')} />
                </div>
              </div>
            )}
          </div>

          {page.open_path && page.open_path !== page.path && (
            <div className="flex items-center justify-between rounded-md border border-panel-2 bg-bg/40 px-3 py-2 text-xs">
              <span className="text-muted">{t('share.sourceObjectHint')}</span>
              <Link
                to={page.open_path}
                onClick={() => onOpenChange(false)}
                className="inline-flex items-center gap-1 font-medium text-accent-fg hover:underline"
              >
                {t('share.openSource')}
                <ExternalLink size={12} aria-hidden />
              </Link>
            </div>
          )}
        </div>

        <DialogFooter>
          <Button variant="ghost" onClick={() => onOpenChange(false)}>
            {t('share.done')}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export function RestoreDeletedPopover({
  recentDeleted,
  onRestored,
}: {
  recentDeleted: DeletedPageMemo[];
  onRestored: (id: number) => void;
}) {
  const { t } = useTranslation('reports');
  const timezone = useTimezone();
  const isAdmin = useIsAdmin();
  const restore = useRestorePage();
  const [open, setOpen] = useState(false);
  const [manualId, setManualId] = useState('');

  if (!isAdmin) return null;

  const triggerRestore = (id: number) => {
    restore.mutate(id, {
      onSuccess: () => {
        toast({ title: t('restore.success', { id }), tone: 'ok' });
        setManualId('');
        onRestored(id);
        setOpen(false);
      },
      onError: err => {
        toast({ title: describeError(err, t('restore.failed')), tone: 'bad' });
      },
    });
  };

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    const parsed = Number.parseInt(manualId.trim(), 10);
    if (!Number.isFinite(parsed) || parsed <= 0) return;
    triggerRestore(parsed);
  };

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <Button variant="secondary">
          <RotateCcw size={13} aria-hidden />
          {t('restore.trigger')}
        </Button>
      </PopoverTrigger>
      <PopoverContent align="end" className="w-80 space-y-3 p-3">
        <div>
          <p className="text-xs font-medium text-fg">{t('restore.title')}</p>
          <p className="mt-0.5 text-[11px] leading-4 text-dim">{t('restore.hint')}</p>
        </div>

        {recentDeleted.length > 0 && (
          <div className="space-y-1.5">
            <span className="text-[11px] font-medium text-muted">{t('restore.recent')}</span>
            <ul className="max-h-40 space-y-1 overflow-y-auto">
              {recentDeleted.map(item => (
                <li
                  key={item.id}
                  className="flex items-center justify-between gap-2 rounded border border-panel-2 bg-bg/70 px-2 py-1.5"
                >
                  <div className="min-w-0">
                    <span className="block truncate text-xs text-fg">{item.title || `#${item.id}`}</span>
                    <span className="flex items-center gap-1.5 font-mono text-[10px] text-dim">
                      <span>#{item.id}</span>
                      <span>·</span>
                      <Ago at={item.deletedAt} timezone={timezone} />
                    </span>
                  </div>
                  <Button
                    size="sm"
                    variant="ghost"
                    disabled={restore.isPending}
                    onClick={() => triggerRestore(item.id)}
                  >
                    {t('restore.action')}
                  </Button>
                </li>
              ))}
            </ul>
          </div>
        )}

        <form onSubmit={handleSubmit} className="space-y-1.5 border-t border-panel-2 pt-2.5">
          <label htmlFor="restore-page-id" className="block text-[11px] font-medium text-muted">
            {t('restore.byIdLabel')}
          </label>
          <div className="flex items-center gap-2">
            <Input
              id="restore-page-id"
              type="number"
              min={1}
              value={manualId}
              onChange={e => setManualId(e.target.value)}
              placeholder={t('restore.byIdPlaceholder')}
              className="h-8 flex-1 font-mono text-xs"
            />
            <Button
              type="submit"
              size="sm"
              variant="primary"
              disabled={restore.isPending || !manualId.trim()}
            >
              {t('restore.action')}
            </Button>
          </div>
        </form>
      </PopoverContent>
    </Popover>
  );
}
