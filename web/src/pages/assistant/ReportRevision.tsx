import { useState } from 'react';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { useTranslation } from 'react-i18next';
import type { ReportSelectionRef } from '../../genui/selection';
import { api, ApiError } from '../../lib/api';
import { useMe } from '../../lib/session';
import { Button, Dialog, DialogContent, DialogFooter } from '../../ui';
import { usePageDetail } from '../reports/api';

type Target = ReportSelectionRef['report'];

export function ReportRevision({ target, reply }: { target: Target; reply: string }) {
  const { t } = useTranslation('assistant');
  const client = useQueryClient();
  const me = useMe();
  const [open, setOpen] = useState(false);
  const { id, version, key } = target;
  const [text, setText] = useState(() => reply.trim().split(/\r?\n/)[0].replace(/^#+\s*/, '').trim());
  const snapshot = usePageDetail(id, version, open);
  const page = snapshot.data;
  const block = page?.snapshot.blocks.find(item => item.key === key);
  const save = useMutation({
    mutationFn: () => api<{ version: number }>('/pages/' + id + '/takeaway', {
      method: 'POST', body: { version, key, text: text.trim() },
    }),
    onSuccess: () => {
      setOpen(false);
      void client.invalidateQueries({ queryKey: ['pages'] });
    },
  });
  if (save.data) return <a className="text-xs text-accent-fg hover:underline"
    href={'/reports/' + id + '/diff?from=' + version + '&to=' + save.data.version}>{t('revision.diff', { version: save.data.version })}</a>;
  const eligible = block && page?.kind === 'conversation' && page.visibility === 'private' &&
    !page.partial && page.owner_id === me.data?.id && page.status !== 'confirmed';
  const conflict = page && page.current_version !== version || save.error instanceof ApiError && save.error.status === 409;
  const valid = text.trim() && text.trim() !== block?.takeaway && [...text.trim()].length <= 240 && !/[\r\n{}[\]]/.test(text.trim());
  const href = '/reports/' + id + '/v/' + version + '?block=' + encodeURIComponent(key);
  return <>
    <Button size="sm" variant="ghost" onClick={() => setOpen(true)}>{t('revision.review')} · {key}</Button>
    <Dialog open={open} onOpenChange={next => { if (!save.isPending) setOpen(next); }}>
      <DialogContent title={t('revision.review')} description={t('followup.report', target)} size="md">
        <div className="space-y-3 text-sm leading-6 [overflow-wrap:anywhere]">
          <a className="text-accent-fg hover:underline" href={href}>{block?.title || key} · {block?.refs?.join(' · ')}</a>
          {snapshot.isPending ? <p>{t('common:loading')}</p> : !eligible ? <p>{t('revision.private')}</p> : conflict ?
            <a className="block text-warn underline" href={'/reports/' + id}>{t('revision.conflict')}</a> : <>
            <div className="rounded-md bg-panel-2 p-3"><div className="text-xs text-muted">{t('revision.before')}</div>{block.takeaway || '—'}</div>
            <label className="block">{t('revision.proposal')}
              <textarea className="mt-1 block w-full rounded-md border border-line bg-bg p-3 text-fg" rows={4}
                value={text} disabled={save.isPending} onChange={e => { setText(e.target.value); save.reset(); }} />
            </label>
            <p className={valid ? 'text-xs text-muted' : 'text-xs text-warn'}>{t('revision.limit')} · {[...text.trim()].length}/240</p>
            {save.isError && <p role="alert" className="text-bad">{t('revision.failed')}</p>}
          </>}
        </div>
        <DialogFooter>
          <Button variant="ghost" disabled={save.isPending} onClick={() => setOpen(false)}>{t('convert.cancel')}</Button>
          <Button variant="primary" disabled={!valid || !eligible || !!conflict || save.isPending} onClick={() => save.mutate()}>{t('revision.apply')}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  </>;
}
