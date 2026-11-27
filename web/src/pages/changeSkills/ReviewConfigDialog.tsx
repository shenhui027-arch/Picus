import { FileCog } from 'lucide-react';
import { useState, type FormEvent } from 'react';
import { useTranslation } from 'react-i18next';
import {
  Button,
  Dialog,
  DialogContent,
  DialogFooter,
  Field,
  Input,
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
  Spinner,
  Textarea,
} from '../../ui';
import { useUpdateChangeSkill, type ChangeSkillDraft, type ConfigEdit, type ConfigFormat } from './api';
import { configFieldsToText, configTextToFields, defaultConfigFormat } from './model';

const formats: ConfigFormat[] = ['nginx', 'redis', 'properties'];

interface EditDraft {
  file: string;
  format: ConfigFormat;
  fieldsText: string;
}

/** The config.apply steps of a draft that a reviewer has to fill in. */
export function configApplySteps(draft: ChangeSkillDraft) {
  return (draft.plan?.steps ?? []).filter(s => s.phase === 'change' && s.action === 'config.apply');
}

/**
 * The same recorded edit repeated for each role (canary, follower) is one review: steps built from
 * the same captured command (same evidence) with the same parameters share one set of fields. Titles
 * are the model's prose and may differ between the copies.
 */
function editGroups(draft: ChangeSkillDraft) {
  const groups = new Map<string, { ids: string[]; title: string }>();
  for (const step of configApplySteps(draft)) {
    const key = JSON.stringify([step.evidence ?? [], Object.entries(step.params ?? {}).sort()]);
    const group = groups.get(key);
    if (group) group.ids.push(step.id);
    else groups.set(key, { ids: [step.id], title: step.title });
  }
  return [...groups.values()];
}

/**
 * "Fill in the configuration edits": a reviewer (an admin other than the author) supplies the file,
 * format and fields of each config.apply step. Only config_edits changes; the rest of the plan is
 * sent back exactly as it was read, which is what the server checks.
 */
export function ReviewConfigTrigger({ draft, onSaved }: { draft: ChangeSkillDraft; onSaved?: (saved: ChangeSkillDraft) => void }) {
  const { t } = useTranslation('changeSkills', { keyPrefix: 'reviewConfig' });
  const update = useUpdateChangeSkill(draft.id);
  const groups = editGroups(draft);
  const [open, setOpen] = useState(false);
  const [edits, setEdits] = useState<Record<string, EditDraft>>({});

  function load() {
    const next: Record<string, EditDraft> = {};
    for (const group of groups) {
      const edit = group.ids.map(id => draft.plan.config_edits?.[id]).find(Boolean);
      next[group.ids[0]] = {
        file: edit?.file ?? '',
        format: edit?.format ?? defaultConfigFormat(draft.plan.component),
        fieldsText: configFieldsToText(edit?.fields),
      };
    }
    setEdits(next);
  }

  function handleOpenChange(next: boolean) {
    if (!next && update.isPending) return;
    if (next) {
      update.reset();
      load();
    }
    setOpen(next);
  }

  function submit(event: FormEvent) {
    event.preventDefault();
    const configEdits: Record<string, ConfigEdit> = { ...draft.plan.config_edits };
    for (const group of groups) {
      const edit = edits[group.ids[0]];
      if (!edit) continue;
      for (const id of group.ids) {
        configEdits[id] = { file: edit.file.trim(), format: edit.format, fields: configTextToFields(edit.fieldsText) };
      }
    }
    update.mutate({ ...draft.plan, config_edits: configEdits }, {
      onSuccess: saved => {
        // The reviewer saw what they saved: publishing it must not count as a change since review.
        onSaved?.(saved);
        setOpen(false);
      },
    });
  }

  const set = (id: string, patch: Partial<EditDraft>) => setEdits(prev => ({ ...prev, [id]: { ...prev[id], ...patch } }));
  const missing = Object.values(edits).some(edit => !edit.file.trim() || configTextToFields(edit.fieldsText) === '{}');

  return (
    <Dialog open={open} onOpenChange={handleOpenChange}>
      <Button onClick={() => handleOpenChange(true)}>
        <FileCog size={14} aria-hidden />
        {t('action')}
      </Button>
      <DialogContent size="md" title={t('title')}>
        <form onSubmit={submit} noValidate className="flex flex-col gap-4">
          <p className="m-0 text-[13px] leading-5 text-muted">{t('note')}</p>
          {groups.map(group => {
            const id = group.ids[0];
            const edit = edits[id];
            if (!edit) return null;
            return (
              <fieldset key={id} className="m-0 grid grid-cols-1 gap-2 rounded-lg border border-line p-3 md:grid-cols-[1fr_140px]">
                <legend className="px-1 text-xs font-medium text-muted">
                  <code className="font-mono text-fg">{group.ids.join(' · ')}</code> {group.title}
                </legend>
                <Field label={t('file')}>
                  {control => (
                    <Input {...control} className="font-mono" placeholder="nginx.conf" value={edit.file} onChange={event => set(id, { file: event.target.value })} />
                  )}
                </Field>
                <Field label={t('format')}>
                  {control => (
                    <Select value={edit.format} onValueChange={value => set(id, { format: value as ConfigFormat })}>
                      <SelectTrigger id={control.id} aria-label={t('format')}><SelectValue /></SelectTrigger>
                      <SelectContent>
                        {formats.map(format => <SelectItem key={format} value={format}>{format}</SelectItem>)}
                      </SelectContent>
                    </Select>
                  )}
                </Field>
                <div className="md:col-span-2">
                  <Field label={t('fields')}>
                    {control => (
                      <Textarea {...control} rows={3} className="font-mono" placeholder="worker_processes=2" value={edit.fieldsText} onChange={event => set(id, { fieldsText: event.target.value })} />
                    )}
                  </Field>
                </div>
              </fieldset>
            );
          })}
          {update.isError && <p role="alert" className="ui-reveal text-[13px] text-bad">{update.error.message}</p>}
          <DialogFooter>
            <Button onClick={() => handleOpenChange(false)}>{t('cancel')}</Button>
            <Button type="submit" variant="primary" disabled={update.isPending || missing}>{update.isPending && <Spinner />}{t('submit')}</Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
