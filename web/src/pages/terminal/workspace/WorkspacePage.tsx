import { ArrowLeft, SquareTerminal, Unplug } from 'lucide-react';
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useParams } from 'react-router';
import { ApiError } from '../../../lib/api';
import { Button } from '../../../ui';
import { useWindow, type WindowDetail } from './api';
import { Workspace } from './Workspace';

function Card({ icon, title, note, children }: { icon: React.ReactNode; title: string; note?: string; children?: React.ReactNode }) {
  return (
    <div className="grid h-full place-items-center p-6">
      <section aria-label={title} className="page-enter flex w-[min(400px,100%)] flex-col gap-4 rounded-[10px] border border-line-strong bg-panel p-5 shadow-2xl shadow-black/50">
        <div className="flex items-start gap-3">
          <span className="grid size-9 shrink-0 place-items-center rounded-lg bg-panel-2 text-muted">{icon}</span>
          <div className="min-w-0">
            <h1 className="text-[15px] font-semibold leading-6">{title}</h1>
            {note && <p className="mt-0.5 break-words text-[13px] leading-5 text-muted">{note}</p>}
          </div>
        </div>
        {children}
      </section>
    </div>
  );
}

function BackLink({ primary }: { primary?: boolean }) {
  const { t } = useTranslation('terminalWorkspace');
  return (
    <Link
      to="/terminal"
      className={primary
        ? 'inline-flex h-[34px] items-center justify-center gap-1.5 rounded-lg bg-accent px-3 text-[13px] font-semibold text-white hover:brightness-110'
        : 'inline-flex h-[34px] items-center justify-center gap-1.5 rounded-lg border border-line-strong px-3 text-[13px] font-medium hover:bg-panel-2'}
    >
      <ArrowLeft size={14} aria-hidden />{t('state.back')}
    </Link>
  );
}

/** The window cannot be used here: over, or not this person's to use. */
function Unusable({ window: win }: { window: WindowDetail }) {
  const { t } = useTranslation('terminalWorkspace');
  const ended = win.status !== 'active';
  const note = ended && win.end_reason ? t(`windowEnd.${win.end_reason}`, { defaultValue: win.end_reason }) : ended ? t('state.expiredNote') : t('state.notYoursNote');
  return (
    <Card icon={<Unplug size={18} aria-hidden />} title={t(ended ? 'state.ended' : 'state.notYours')} note={note}>
      <div className="flex justify-end"><BackLink primary /></div>
    </Card>
  );
}

/** `/terminal/w/:id`: the workspace of one window (the id is the approval's). */
export function WorkspacePage() {
  const { t } = useTranslation('terminalWorkspace');
  const id = Number(useParams().id);
  const query = useWindow(id);
  const [opened, setOpened] = useState<number | null>(null);

  if (query.isPending) {
    return (
      <div role="status" aria-label={t('state.loading')} className="flex h-full flex-col">
        <div className="flex h-10 shrink-0 items-center gap-3 border-b border-panel-2 bg-panel px-3">
          <span className="ui-skeleton h-3 w-32 rounded" />
          <span className="ui-skeleton h-3 w-14 rounded" />
        </div>
        <div className="h-9 shrink-0 border-b border-panel-2 bg-sidebar" />
        <div className="grid min-h-0 flex-1 place-items-center bg-code-bg">
          <span className="flex items-center gap-2 text-xs text-dim"><SquareTerminal size={14} aria-hidden />{t('state.loading')}</span>
        </div>
      </div>
    );
  }
  // A failed refresh keeps the window it had; only a first load that failed shows here.
  if (!query.data) {
    const status = query.error instanceof ApiError ? query.error.status : 0;
    // Not there, or not for this account (a read-only one): asking again changes nothing.
    const final = status === 404 || status === 403;
    return (
      <Card icon={<Unplug size={18} aria-hidden />} title={status === 404 ? t('state.notFound') : status === 403 ? query.error.message : t('state.failed')} note={final ? undefined : query.error?.message}>
        <div className="flex justify-end gap-2">
          <BackLink primary={final} />
          {!final && <Button variant="primary" onClick={() => void query.refetch()}>{t('state.retry')}</Button>}
        </div>
      </Card>
    );
  }
  const win = query.data;
  // Once open, the workspace stays when the window ends, so its scrollback stays readable.
  if (opened !== win.id && (win.status !== 'active' || !win.can_use)) return <Unusable window={win} />;
  if (opened !== win.id) setOpened(win.id);
  return <Workspace key={win.id} window={win} fetchedAt={query.dataUpdatedAt} />;
}

