import { useId, useState, type FormEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { ApiError, errorText } from '../../lib/api';
import { Button, Dialog, DialogContent, DialogFooter, Field, Input, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, Spinner } from '../../ui';
import { importTypes, useDocumentFacets, useUpdateDocumentAttrs, type DocType, type DocumentAttrs, type DocumentFacets, type KnowledgeDocument } from './api';
import { useDateFormat } from './common';

const textAttrs = ['service', 'environment', 'owner'] as const;
type TextAttr = (typeof textAttrs)[number];
type AttrName = TextAttr | 'type' | 'verified_at';

/**
 * Edits the attributes of an imported document. The form works from the document as it was when
 * the dialog opened: a refresh behind it changes neither the fields nor what counts as edited, so
 * only what the user changed is sent and someone else's change to another field is left alone.
 */
export function AttrsDialog({ doc: current, onClose }: { doc: KnowledgeDocument; onClose: () => void }) {
  const [doc] = useState(current);
  const { t } = useTranslation('knowledge');
  const date = useDateFormat();
  const facets = useDocumentFacets().data;
  const save = useUpdateDocumentAttrs(doc.id);
  const [text, setText] = useState<Record<TextAttr, string>>({ service: doc.service, environment: doc.environment, owner: doc.owner });
  const [type, setType] = useState<DocType>(doc.type);
  const [verified, setVerified] = useState(doc.verified_at ?? '');
  const today = date.today();
  const busy = save.isPending;

  const saveError = save.error instanceof ApiError ? save.error : null;
  const errorField: AttrName | undefined =
    saveError?.code === 'knowledge.attr_too_long' || saveError?.code === 'knowledge.attr_invalid_text' ? textAttrs.find(name => name === saveError.details?.field)
    : saveError?.code === 'knowledge.invalid_verified' ? 'verified_at'
    : saveError?.code === 'knowledge.invalid_type' ? 'type'
    : undefined;
  // The server names the field by its key; the sentence uses its display name.
  const errorMessage = saveError
    ? errorText(saveError.code, { ...saveError.details, ...(errorField ? { field: t(`attrs.${errorField}`) } : {}) }, saveError.message)
    : save.error?.message;
  const fieldError = (name: AttrName) => (errorField === name ? errorMessage : undefined);
  const formError = save.error && !errorField ? errorMessage : undefined;

  function submit(event: FormEvent) {
    event.preventDefault();
    const changes: DocumentAttrs = {};
    for (const key of textAttrs) {
      const value = text[key].trim();
      if (value !== doc[key]) changes[key] = value;
    }
    if (type !== doc.type) changes.type = type;
    if ((verified || null) !== doc.verified_at) changes.verified_at = verified || null;
    if (Object.keys(changes).length === 0) return onClose();
    save.mutate(changes, { onSuccess: onClose });
  }

  const textField = (key: TextAttr, autofocus = false) => (
    <TextAttrField
      name={key}
      value={text[key]}
      onChange={value => setText(current => ({ ...current, [key]: value }))}
      suggestions={facets}
      error={fieldError(key)}
      disabled={busy}
      autofocus={autofocus}
    />
  );

  return (
    // Closing is refused while saving, so the outcome is never lost.
    <Dialog open onOpenChange={open => !open && !busy && onClose()}>
      <DialogContent
        size="md"
        title={t('attrs.editTitle')}
        onEscapeKeyDown={event => busy && event.preventDefault()}
        onInteractOutside={event => busy && event.preventDefault()}
      >
        <form onSubmit={submit} className="grid gap-x-4 gap-y-3 sm:grid-cols-2">
          {textField('service', true)}
          {textField('environment')}
          <Field label={t('attrs.type')} error={fieldError('type')}>
            {control => (
              <Select value={type} onValueChange={value => setType(value as DocType)} disabled={busy}>
                <SelectTrigger {...control}><SelectValue /></SelectTrigger>
                <SelectContent>{importTypes.map(value => <SelectItem key={value} value={value}>{t(`type.${value}`)}</SelectItem>)}</SelectContent>
              </Select>
            )}
          </Field>
          {textField('owner')}
          <div className="sm:col-span-2">
            <Field label={t('attrs.verified_at')} error={fieldError('verified_at')}>
              {control => (
                <div className="flex items-center gap-2">
                  <Input {...control} type="date" max={today} value={verified} onChange={event => setVerified(event.target.value)} disabled={busy} className="w-auto" />
                  <Button size="sm" variant="ghost" disabled={busy || verified === today} onClick={() => setVerified(today)}>{t('attrs.today')}</Button>
                </div>
              )}
            </Field>
          </div>

          {formError && <p role="alert" className="ui-reveal text-[13px] leading-5 text-bad-text sm:col-span-2">{formError}</p>}

          <div className="sm:col-span-2">
            <DialogFooter>
              <Button onClick={onClose} disabled={busy}>{t('attrs.cancel')}</Button>
              <Button type="submit" variant="primary" disabled={busy}>
                {busy && <Spinner />}
                {busy ? t('attrs.saving') : t('attrs.save')}
              </Button>
            </DialogFooter>
          </div>
        </form>
      </DialogContent>
    </Dialog>
  );
}

/** A free-text attribute, offering the values other documents already use. */
function TextAttrField({ name, value, onChange, suggestions, error, disabled, autofocus }: {
  name: TextAttr;
  value: string;
  onChange: (value: string) => void;
  suggestions: DocumentFacets | undefined;
  error: string | undefined;
  disabled: boolean;
  autofocus: boolean;
}) {
  const { t } = useTranslation('knowledge');
  const listId = useId();
  const values = suggestions?.[name] ?? [];
  return (
    <Field label={t(`attrs.${name}`)} error={error}>
      {control => (
        <>
          <Input {...control} data-autofocus={autofocus || undefined} list={values.length > 0 ? listId : undefined} autoComplete="off" value={value} onChange={event => onChange(event.target.value)} disabled={disabled} />
          {values.length > 0 && <datalist id={listId}>{values.map(item => <option key={item.value} value={item.value} />)}</datalist>}
        </>
      )}
    </Field>
  );
}
