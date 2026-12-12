import { useState, type FormEvent } from 'react';
import { RotateCcw } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { useIsAdmin, useTimezone } from '../../lib/session';
import { Button, Input, Popover, PopoverContent, PopoverTrigger, toast } from '../../ui';
import { Ago } from '../../ui/Time';
import { describeError, useRestorePage, type DeletedPageMemo } from './api';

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
