import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useEffect, useId, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { api } from '../../lib/api';
import { formatClock, formatNumber } from '../../lib/format';
import { useIsAdmin, useMe, useTimezone } from '../../lib/session';
import { BlockError, Button, EmptyState, Panel, SkeletonRows, Textarea } from '../../ui';

interface SiteNotes {
  content: string;
  updated_by: string;
  updated_at: string | null;
  max_bytes: number;
}

const bytes = (text: string) => new TextEncoder().encode(text.trim()).length;

function NotesForm({ saved, admin, onDirty }: { saved: SiteNotes; admin: boolean; onDirty: (dirty: boolean) => void }) {
  const { t } = useTranslation('investigate', { keyPrefix: 'notes' });
  const client = useQueryClient();
  const timezone = useTimezone();
  const [base, setBase] = useState(saved);
  const [content, setContent] = useState(saved.content);
  const [done, setDone] = useState(false);
  const id = useId();
  const changed = content.trim() !== base.content;
  if (saved.updated_at !== base.updated_at && !changed) {
    setBase(saved);
    setContent(saved.content);
    setDone(false);
  }
  const save = useMutation({
    // The notes the edit started from: the server refuses the save when someone changed them since.
    mutationFn: (text: string) => api<SiteNotes>('/site-notes', { method: 'PUT', body: { content: text, updated_at: base.updated_at } }),
    onSuccess: next => {
      setBase(next);
      setContent(next.content);
      client.setQueryData(['site-notes'], next);
      setDone(true);
    },
  });
  const size = bytes(content);
  const over = size > base.max_bytes;
  useEffect(() => onDirty(changed), [changed, onDirty]);

  return (
    <form
      className="flex flex-col gap-3 px-[var(--panel-gutter)] py-4"
      onSubmit={event => {
        event.preventDefault();
        setDone(false);
        save.mutate(content);
      }}
    >
      <label htmlFor={id} className="sr-only">{t('label')}</label>
      <Textarea
        id={id}
        editor
        rows={12}
        value={content}
        readOnly={!admin}
        aria-invalid={over || undefined}
        aria-describedby={id + '-size'}
        placeholder={t('placeholder')}
        onChange={event => { setDone(false); setContent(event.target.value); }}
      />
      <div className="flex flex-wrap items-center justify-between gap-3 text-[13px]">
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
          <span id={id + '-size'} className={`tabular-nums ${over ? 'text-bad' : 'text-muted'}`}>{t('size', { size: formatNumber(size), max: formatNumber(base.max_bytes) })}</span>
          {base.updated_at && <span className="text-dim">{t('updated', { who: base.updated_by, at: formatClock(base.updated_at, timezone, true) })}</span>}
        </div>
        {admin && (
          <div className="flex flex-wrap items-center gap-3">
            {done && <span role="status" className="ui-reveal text-[13px] text-ok">{t('saved')}</span>}
            {save.isError && <span role="alert" className="ui-reveal text-[13px] text-bad">{save.error.message}</span>}
            <Button type="submit" variant="primary" disabled={save.isPending || over || !changed}>{t('save')}</Button>
          </div>
        )}
      </div>
    </form>
  );
}

interface Candidate {
  id: number;
  content: string;
  created_by: string;
  created_by_name: string;
  created_at: string;
}

/**
 * Corrections people gave conversation replies, waiting for an administrator to merge them into the
 * notes or dismiss them. Only administrators see them: they come from private conversations.
 * Merging waits while the notes above have an unsaved edit, which the merge would overwrite.
 */
function Candidates({ dirty }: { dirty: boolean }) {
  const { t } = useTranslation('investigate', { keyPrefix: 'notes' });
  const client = useQueryClient();
  const timezone = useTimezone();
  const list = useQuery({ queryKey: ['site-notes', 'candidates'], queryFn: () => api<{ items: Candidate[]; total: number }>('/site-notes/candidates'), retry: false });
  const act = useMutation({
    mutationFn: ({ id, action }: { id: number; action: 'merge' | 'dismiss' }) => api<SiteNotes | undefined>(`/site-notes/candidates/${id}/${action}`, { method: 'POST' }),
    onSuccess: notes => {
      if (notes) client.setQueryData(['site-notes'], notes);
      void client.invalidateQueries({ queryKey: ['site-notes', 'candidates'] });
    },
  });
  if (list.isError) {
    return (
      <div className="border-t border-line">
        <BlockError message={t('candidatesFailed', { message: list.error.message })} retryLabel={t('retry')} onRetry={() => void list.refetch()} />
      </div>
    );
  }
  const items = list.data?.items ?? [];
  if (items.length === 0) return null;
  return (
    <div className="flex flex-col gap-2 border-t border-line px-[var(--panel-gutter)] py-4">
      <h3 className="m-0 text-[13px] font-medium">{t('candidates', { count: list.data?.total ?? items.length })}</h3>
      <ul className="m-0 flex list-none flex-col gap-2 p-0">
        {items.map(item => (
          <li key={item.id} className="ui-reveal flex flex-wrap items-center gap-x-3 gap-y-1.5 rounded-lg border border-line bg-panel-2 px-3 py-2 text-[13px]">
            <p className="m-0 min-w-0 flex-1 whitespace-pre-wrap break-words">{item.content}</p>
            <span className="text-xs text-dim">{t('candidateFrom', { who: item.created_by_name || item.created_by, at: formatClock(item.created_at, timezone, true) })}</span>
            <span className="flex gap-1.5">
              <Button size="sm" variant="secondary" disabled={act.isPending || dirty} onClick={() => act.mutate({ id: item.id, action: 'merge' })}>{t('merge')}</Button>
              <Button size="sm" variant="ghost" disabled={act.isPending} onClick={() => act.mutate({ id: item.id, action: 'dismiss' })}>{t('dismiss')}</Button>
            </span>
          </li>
        ))}
      </ul>
      {dirty && <p className="ui-reveal m-0 text-xs text-dim">{t('dirty')}</p>}
      {act.isError && <p role="alert" className="ui-reveal m-0 text-[13px] text-bad">{act.error.message}</p>}
    </div>
  );
}

/** Settings → site notes: what the agent is told about this environment in every conversation, investigation and workflow AI step. */
export function SiteNotesSection() {
  const { t } = useTranslation('investigate', { keyPrefix: 'notes' });
  const me = useMe();
  const admin = useIsAdmin();
  const notes = useQuery({ queryKey: ['site-notes'], queryFn: () => api<SiteNotes>('/site-notes'), retry: false });
  const [dirty, setDirty] = useState(false);

  return (
    <div className="flex max-w-[720px] flex-col gap-4">
      {me.data && !admin && <p className="m-0 text-[13px] text-muted">{t('adminOnly')}</p>}
      <Panel title={t('title')}>
        {notes.isPending && <SkeletonRows rows={3} label={t('loading')} />}
        {notes.isError && (
          <EmptyState compact tone="bad" title={t('loadFailed')} action={<Button size="sm" onClick={() => void notes.refetch()}>{t('retry')}</Button>}>
            {notes.error.message}
          </EmptyState>
        )}
        {notes.data && <NotesForm saved={notes.data} admin={admin} onDirty={setDirty} />}
        {notes.data && admin && <Candidates dirty={dirty} />}
      </Panel>
    </div>
  );
}
