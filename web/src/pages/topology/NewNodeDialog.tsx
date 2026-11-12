import { useEffect, useId, useRef, useState, type FormEvent } from 'react';
import { Button } from '../../ui';
import { useCreateNode, type NodeKind, type TopoNode } from './api';
import { kinds } from './labels';
import { t } from './text';

const inputClass = 'h-8 w-full rounded-lg border border-line-strong bg-bg px-2.5 text-[13px] text-fg placeholder:text-dim';

/** Adds a node by hand: a system the automatic sources cannot see. Manual nodes never expire. */
export function NewNodeDialog({ shown, onClose, onCreated }: { shown: boolean; onClose: () => void; onCreated: (node: TopoNode) => void }) {
  const create = useCreateNode();
  const dialog = useRef<HTMLFormElement>(null);
  const titleId = useId();
  const fieldId = useId();
  const [kind, setKind] = useState<NodeKind>('service');
  const [name, setName] = useState('');
  const [subtype, setSubtype] = useState('');
  const [description, setDescription] = useState('');

  useEffect(() => {
    dialog.current?.querySelector('input')?.focus();
  }, []);

  function submit(event: FormEvent) {
    event.preventDefault();
    create.mutate(
      { kind, name: name.trim(), subtype: subtype.trim() || undefined, description: description.trim() || undefined },
      { onSuccess: node => { onCreated(node); onClose(); } },
    );
  }

  return (
    <div data-shown={shown} className="topo-scrim fixed inset-0 z-50 grid place-items-center bg-black/60 p-4" onKeyDown={event => event.key === 'Escape' && !create.isPending && onClose()}>
      <form ref={dialog} onSubmit={submit} role="dialog" aria-modal="true" aria-labelledby={titleId} data-shown={shown} className="topo-pop flex w-full max-w-[440px] flex-col gap-3 rounded-[10px] border border-line bg-panel p-4">
        <h2 id={titleId} className="text-sm font-semibold">{t('newNode.title')}</h2>
        <div className="flex flex-col gap-1">
          <label htmlFor={`${fieldId}-kind`} className="text-[13px] font-medium">{t('newNode.kind')}</label>
          <select id={`${fieldId}-kind`} value={kind} onChange={event => setKind(event.target.value as NodeKind)} className={inputClass}>
            {kinds.map(value => <option key={value} value={value}>{t(`kind.${value}`)}</option>)}
          </select>
        </div>
        <div className="flex flex-col gap-1">
          <label htmlFor={`${fieldId}-name`} className="text-[13px] font-medium">{t('newNode.name')}</label>
          <input id={`${fieldId}-name`} required maxLength={120} value={name} onChange={event => setName(event.target.value)} className={`${inputClass} font-mono`} />
        </div>
        <div className="flex flex-col gap-1">
          <label htmlFor={`${fieldId}-subtype`} className="text-[13px] font-medium">{t('newNode.subtype')}</label>
          <input id={`${fieldId}-subtype`} value={subtype} onChange={event => setSubtype(event.target.value)} placeholder={t('newNode.subtypePlaceholder')} className={inputClass} />
        </div>
        <div className="flex flex-col gap-1">
          <label htmlFor={`${fieldId}-description`} className="text-[13px] font-medium">{t('newNode.description')}</label>
          <textarea id={`${fieldId}-description`} rows={2} value={description} onChange={event => setDescription(event.target.value)} className={`${inputClass} h-auto py-1.5 leading-5`} />
        </div>
        {create.isError && <p role="alert" className="text-[13px] leading-5 text-bad">{create.error.message}</p>}
        <div className="flex justify-end gap-2">
          <Button onClick={onClose} disabled={create.isPending}>{t('newNode.cancel')}</Button>
          <Button type="submit" variant="primary" disabled={create.isPending || name.trim() === ''}>{t(create.isPending ? 'newNode.creating' : 'newNode.create')}</Button>
        </div>
      </form>
    </div>
  );
}
