import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useId, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { api } from '../../lib/api';
import { useMe } from '../../lib/session';
import { Button, EmptyState, Panel, Textarea } from '../../ui';

interface SiteNotes {
  content: string;
  updated_by: string;
  updated_at: string | null;
  max_bytes: number;
}

const bytes = (text: string) => new TextEncoder().encode(text.trim()).length;

function NotesForm({ saved, admin }: { saved: SiteNotes; admin: boolean }) {
  const { t } = useTranslation('investigate', { keyPrefix: 'notes' });
  const client = useQueryClient();
  const [content, setContent] = useState(saved.content);
  const [done, setDone] = useState(false);
  const id = useId();
  const save = useMutation({
    mutationFn: (text: string) => api<SiteNotes>('/site-notes', { method: 'PUT', body: { content: text } }),
    onSuccess: next => {
      client.setQueryData(['site-notes'], next);
      setDone(true);
    },
  });
  const size = bytes(content);
  const over = size > saved.max_bytes;
  const changed = content.trim() !== saved.content;

  return (
    <form
      className="flex flex-col gap-3 px-4 py-4"
      onSubmit={event => {
        event.preventDefault();
        setDone(false);
        save.mutate(content);
      }}
    >
      <label htmlFor={id} className="text-[13px] font-medium">{t('label')}</label>
      <Textarea
        id={id}
        editor
        rows={12}
        value={content}
        readOnly={!admin}
        aria-invalid={over || undefined}
        placeholder={t('placeholder')}
        onChange={event => { setDone(false); setContent(event.target.value); }}
      />
      <div className="flex flex-wrap items-center gap-3 text-[13px]">
        <span className={`tabular-nums ${over ? 'text-bad' : 'text-muted'}`}>{t('size', { size, max: saved.max_bytes })}</span>
        {saved.updated_at && <span className="text-dim">{t('updated', { who: saved.updated_by, at: new Date(saved.updated_at).toLocaleString() })}</span>}
      </div>
      {admin && (
        <div className="flex flex-wrap items-center gap-3">
          <Button type="submit" variant="primary" disabled={save.isPending || over || !changed}>{t('save')}</Button>
          {done && <span role="status" className="ui-reveal text-[13px] text-ok">{t('saved')}</span>}
          {save.isError && <span role="alert" className="ui-reveal text-[13px] text-bad">{save.error.message}</span>}
        </div>
      )}
    </form>
  );
}

/** Settings → site notes: what the agent is told about this environment in every conversation, investigation and workflow AI step. */
export function SiteNotesSection() {
  const { t } = useTranslation('investigate', { keyPrefix: 'notes' });
  const me = useMe();
  const admin = me.data?.role === 'admin';
  const notes = useQuery({ queryKey: ['site-notes'], queryFn: () => api<SiteNotes>('/site-notes'), retry: false });

  return (
    <div className="flex flex-col gap-4">
      <h2 className="text-base font-semibold leading-6">{t('title')}</h2>
      {me.data && !admin && <p className="m-0 text-[13px] text-muted">{t('adminOnly')}</p>}
      <Panel>
        {notes.isPending && <EmptyState title={t('loading')} />}
        {notes.isError && (
          <EmptyState tone="bad" title={t('loadFailed')} action={<Button onClick={() => void notes.refetch()}>{t('retry')}</Button>}>
            {notes.error.message}
          </EmptyState>
        )}
        {notes.data && <NotesForm key={notes.data.updated_at ?? ''} saved={notes.data} admin={admin} />}
      </Panel>
    </div>
  );
}
