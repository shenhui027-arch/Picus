import { useRef, useState, type FormEvent, type RefObject } from 'react';
import { useTranslation } from 'react-i18next';
import { Button, Dialog, DialogContent, DialogFooter, Field, Input, Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '../../ui';
import { useCreateNode, type NodeKind, type TopoNode } from './api';
import { kinds } from './labels';

const textareaClass = 'motion-fast w-full rounded-lg border border-line-strong bg-bg px-2.5 py-1.5 text-[13px] leading-5 text-fg transition-colors placeholder:text-dim hover:border-dim focus-visible:border-accent-fg';

/** The form inside the dialog; it is mounted afresh each time the dialog opens, so it starts empty. */
function NewNodeForm({ nameRef, onDone, onCreated }: { nameRef: RefObject<HTMLInputElement | null>; onDone: () => void; onCreated: (node: TopoNode) => void }) {
  const { t } = useTranslation('topology');
  const create = useCreateNode();
  const [kind, setKind] = useState<NodeKind>('service');
  const [name, setName] = useState('');
  const [subtype, setSubtype] = useState('');
  const [description, setDescription] = useState('');

  function submit(event: FormEvent) {
    event.preventDefault();
    create.mutate(
      { kind, name: name.trim(), subtype: subtype.trim() || undefined, description: description.trim() || undefined },
      { onSuccess: node => { onCreated(node); onDone(); } },
    );
  }

  return (
    <form onSubmit={submit} className="flex flex-col gap-3">
      <Field label={t('newNode.kind')}>
        {control => (
          <Select value={kind} onValueChange={value => setKind(value as NodeKind)}>
            <SelectTrigger {...control}><SelectValue /></SelectTrigger>
            <SelectContent>{kinds.map(value => <SelectItem key={value} value={value}>{t(`kind.${value}`)}</SelectItem>)}</SelectContent>
          </Select>
        )}
      </Field>
      <Field label={t('newNode.name')}>
        {control => <Input {...control} ref={nameRef} required maxLength={120} value={name} onChange={event => setName(event.target.value)} className="font-mono" />}
      </Field>
      <Field label={t('newNode.subtype')}>
        {control => <Input {...control} value={subtype} onChange={event => setSubtype(event.target.value)} placeholder={t('newNode.subtypePlaceholder')} />}
      </Field>
      <Field label={t('newNode.description')} error={create.isError ? create.error.message : undefined}>
        {control => <textarea {...control} rows={2} value={description} onChange={event => setDescription(event.target.value)} className={textareaClass} />}
      </Field>
      <DialogFooter>
        <Button onClick={onDone} disabled={create.isPending}>{t('newNode.cancel')}</Button>
        <Button type="submit" variant="primary" disabled={create.isPending || name.trim() === ''}>{t(create.isPending ? 'newNode.creating' : 'newNode.create')}</Button>
      </DialogFooter>
    </form>
  );
}

/** Adds a node by hand: a system the automatic sources cannot see. Manual nodes never expire. */
export function NewNodeDialog({ open, onOpenChange, onCreated }: { open: boolean; onOpenChange: (open: boolean) => void; onCreated: (node: TopoNode) => void }) {
  const { t } = useTranslation('topology');
  const nameRef = useRef<HTMLInputElement>(null);
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent title={t('newNode.title')} onOpenAutoFocus={event => { event.preventDefault(); nameRef.current?.focus(); }}>
        <NewNodeForm nameRef={nameRef} onDone={() => onOpenChange(false)} onCreated={onCreated} />
      </DialogContent>
    </Dialog>
  );
}
