import { useEffect, useState, type FormEvent } from 'react';
import { BookmarkPlus } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Badge, Button, Dialog, DialogContent, DialogFooter, Input, Spinner, toast } from '../../ui';
import { describeError, useSavePersonalTemplate } from './api';
import { usePageLabels } from './labels';
import type { PageDetail } from './types';

const MAX_NAME_LENGTH = 80;

export function SaveTemplateDialog({
  page,
  open,
  onOpenChange,
}: {
  page: PageDetail;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const { t } = useTranslation('reports');
  const { resolveLabel } = usePageLabels();
  const saveTemplate = useSavePersonalTemplate(page.id);

  const defaultName = [...(resolveLabel(page.title_key, page.title) || '')]
    .slice(0, MAX_NAME_LENGTH)
    .join('');
  const [name, setName] = useState(defaultName);
  const [errorMsg, setErrorMsg] = useState('');

  useEffect(() => {
    if (open) {
      setName(defaultName);
      setErrorMsg('');
      saveTemplate.reset();
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, page.id, page.version]);

  const baseTitle =
    resolveLabel(page.template_title_key, page.template_title) ||
    (page.template_key ? t(`templates.titles.${page.template_key}`, { defaultValue: page.template_key }) : '');

  const trimmed = name.trim();
  const charCount = [...trimmed].length;
  const tooLong = charCount > MAX_NAME_LENGTH;

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (!trimmed) {
      setErrorMsg(t('personalTemplates.nameRequired'));
      return;
    }
    if (tooLong) {
      setErrorMsg(t('personalTemplates.nameTooLong', { max: MAX_NAME_LENGTH }));
      return;
    }
    setErrorMsg('');
    saveTemplate.mutate(
      { name: trimmed, version: page.version },
      {
        onSuccess: created => {
          toast({ title: t('personalTemplates.savedToast', { name: created.name }), tone: 'ok' });
          onOpenChange(false);
        },
        onError: err => {
          setErrorMsg(describeError(err, t('personalTemplates.saveFailed')));
        },
      },
    );
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent
        size="sm"
        title={
          <span className="inline-flex items-center gap-1.5">
            <BookmarkPlus size={15} aria-hidden className="text-accent-fg" />
            {t('personalTemplates.saveTitle')}
          </span>
        }
        description={t('personalTemplates.saveHint')}
      >
        <form id="save-personal-template" onSubmit={handleSubmit} noValidate className="space-y-3.5">
          {baseTitle && (
            <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-panel-2 bg-bg/60 px-3 py-2 text-xs">
              <span className="truncate text-muted">
                {t('personalTemplates.baseTemplate', { name: baseTitle })}
              </span>
              <Badge tone="neutral">{`v${page.version}`}</Badge>
            </div>
          )}

          <div className="space-y-1.5">
            <div className="flex items-center justify-between gap-2 text-xs">
              <label htmlFor="personal-template-name" className="font-medium text-fg">
                {t('personalTemplates.nameLabel')}
              </label>
              <span className={tooLong ? 'font-mono text-bad' : 'font-mono text-dim'}>
                {charCount}/{MAX_NAME_LENGTH}
              </span>
            </div>
            <Input
              id="personal-template-name"
              data-autofocus
              value={name}
              maxLength={MAX_NAME_LENGTH + 20}
              disabled={saveTemplate.isPending}
              placeholder={t('personalTemplates.namePlaceholder')}
              aria-invalid={Boolean(errorMsg) || tooLong || undefined}
              onChange={e => {
                setName(e.target.value);
                if (errorMsg) setErrorMsg('');
              }}
            />
            {errorMsg && (
              <p role="alert" className="m-0 text-xs text-bad">
                {errorMsg}
              </p>
            )}
          </div>
        </form>

        <DialogFooter>
          <Button variant="ghost" disabled={saveTemplate.isPending} onClick={() => onOpenChange(false)}>
            {t('personalTemplates.cancel')}
          </Button>
          <Button
            type="submit"
            form="save-personal-template"
            variant="primary"
            disabled={saveTemplate.isPending || !trimmed || tooLong}
          >
            {saveTemplate.isPending && <Spinner size={13} />}
            {t('personalTemplates.saveAction')}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
