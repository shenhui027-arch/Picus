import { ArrowLeft, Unplug } from 'lucide-react';
import { Suspense, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useParams } from 'react-router';
import { lazyRetry } from '../../../app/ErrorBoundary';
import { ApiError } from '../../../lib/api';
import { Button, buttonClass, EmptyState } from '../../../ui';
import { useWindow, type WindowDetail } from './api';

const Workspace = lazyRetry(async () => ({ default: (await import('./Workspace')).Workspace }));

function WorkspaceSkeleton({ label }: { label: string }) {
  return (
    <div role="status" aria-label={label} className="flex h-full flex-col">
      <div className="flex h-10 shrink-0 items-center gap-3 border-b border-panel-2 bg-panel px-3">
        <span className="ui-skeleton h-3 w-32 rounded" />
        <span className="ui-skeleton h-3 w-14 rounded" />
      </div>
      <div className="h-9 shrink-0 border-b border-panel-2 bg-sidebar" />
      <div className="min-h-0 flex-1 bg-code-bg p-4">
        <div className="flex flex-col gap-2.5">
          <span className="ui-skeleton h-3 w-48 rounded opacity-35" />
          <span className="ui-skeleton h-3 w-72 rounded opacity-25" />
          <span className="ui-skeleton h-3 w-56 rounded opacity-20" />
        </div>
      </div>
    </div>
  );
}

function Card({ title, note, tone = 'neutral', action }: { title: string; note?: string; tone?: 'neutral' | 'bad'; action: ReactNode }) {
  return (
    <div className="grid h-full place-items-center p-6">
      <section aria-label={title} className="page-enter w-[min(420px,100%)] rounded-[10px] border border-line-strong bg-panel shadow-modal">
        <EmptyState
          tone={tone}
          icon={<Unplug size={18} aria-hidden />}
          title={title}
          action={action}
        >
          {note}
        </EmptyState>
      </section>
    </div>
  );
}

function BackLink({ primary }: { primary?: boolean }) {
  const { t } = useTranslation('terminalWorkspace');
  return (
    <Link to="/terminal" className={buttonClass({ variant: primary ? 'primary' : 'secondary' })}>
      <ArrowLeft size={14} aria-hidden />{t('state.back')}
    </Link>
  );
}

/** The window cannot be used here: over, or not this person's to use. */
function Unusable({ window: win }: { window: WindowDetail }) {
  const { t } = useTranslation('terminalWorkspace');
  const ended = win.status !== 'active';
  let note = t('state.notYoursNote');
  if (ended) {
    note = !win.end_reason || win.end_reason === 'expired'
      ? t('state.expiredNote')
      : t(`windowEnd.${win.end_reason}`, { defaultValue: '' });
  }
  return (
    <Card title={t(ended ? 'state.ended' : 'state.notYours')} note={note} action={<BackLink primary />} />
  );
}

/** `/terminal/w/:id`: the workspace of one window (the id is the approval's). */
export function WorkspacePage() {
  const { t } = useTranslation('terminalWorkspace');
  const id = Number(useParams().id);
  const query = useWindow(id);
  const [opened, setOpened] = useState<number | null>(null);

  if (query.isPending) {
    return <WorkspaceSkeleton label={t('state.loading')} />;
  }
  // A failed refresh keeps the window it had; only a first load that failed shows here.
  if (!query.data) {
    const status = query.error instanceof ApiError ? query.error.status : 0;
    // Not there, or not for this account (a read-only one): asking again changes nothing.
    const final = status === 404 || status === 403;
    return (
      <Card
        tone={final ? 'neutral' : 'bad'}
        title={status === 404 ? t('state.notFound') : status === 403 ? query.error.message : t('state.failed')}
        note={final ? undefined : query.error?.message}
        action={(
          <>
            <BackLink primary={final} />
            {!final && <Button variant="primary" onClick={() => void query.refetch()}>{t('state.retry')}</Button>}
          </>
        )}
      />
    );
  }
  const win = query.data;
  // Once open, the workspace stays when the window ends, so its scrollback stays readable.
  if (opened !== win.id && (win.status !== 'active' || !win.can_use)) return <Unusable window={win} />;
  if (opened !== win.id) setOpened(win.id);
  return (
    <Suspense fallback={<WorkspaceSkeleton label={t('state.loading')} />}>
      <Workspace key={win.id} window={win} fetchedAt={query.dataUpdatedAt} />
    </Suspense>
  );
}

