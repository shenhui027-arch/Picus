import type { TFunction } from 'i18next';
import { useState, type ChangeEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { Badge, Button, Dialog, DialogContent, DialogFooter } from '../../ui';
import { useImportSkills, type ImportResult } from './api';

/** Maps the server's skip reason text to a localized message when it sent no error code. */
function skipReason(reason: string, t: TFunction<'skills', 'import'>): string {
  if (reason === '已有同名技能，没有覆盖') return t('reasonNameTaken');
  if (
    reason.startsWith('技能名称') ||
    reason.startsWith('一句话说明') ||
    reason.startsWith('分类不超过') ||
    reason.startsWith('步骤正文') ||
    reason.startsWith('建议使用的工具') ||
    reason.startsWith('工具名')
  ) {
    return t('reasonInvalid');
  }
  return reason;
}

/** Reads a skill bundle file, sends it, and lists what happened to each skill. */
export function ImportDialog({ open, onDone }: { open: boolean; onDone: () => void }) {
  const { t } = useTranslation('skills', { keyPrefix: 'import' });
  const { t: tc } = useTranslation('skills');
  const importSkills = useImportSkills();
  const [problem, setProblem] = useState('');
  const [results, setResults] = useState<ImportResult[] | null>(null);

  async function choose(event: ChangeEvent<HTMLInputElement>) {
    const file = event.target.files?.[0];
    event.target.value = '';
    if (!file) return;
    setProblem('');
    setResults(null);
    let bundle: unknown;
    try {
      bundle = JSON.parse(await file.text());
    } catch {
      setProblem(t('invalidFile'));
      return;
    }
    if (
      !bundle ||
      typeof bundle !== 'object' ||
      (bundle as { picus_skills?: unknown }).picus_skills !== 1 ||
      !Array.isArray((bundle as { skills?: unknown }).skills)
    ) {
      setProblem(t('invalidFile'));
      return;
    }
    if ((bundle as { skills: unknown[] }).skills.length === 0) {
      setProblem(t('emptyFile'));
      return;
    }
    importSkills.mutate(bundle, { onSuccess: data => setResults(data.results) });
  }

  const created = results?.filter(item => item.status === 'created').length ?? 0;
  return (
    <Dialog open={open} onOpenChange={next => { if (!next) onDone(); }}>
      <DialogContent title={t('title')} description={t('help')}>
        <input
          type="file" accept="application/json,.json" aria-label={t('fileLabel')} onChange={event => void choose(event)} disabled={importSkills.isPending}
          className="text-[13px] file:motion-fast file:mr-3 file:h-8 file:cursor-pointer file:rounded-lg file:border file:border-line-strong file:bg-panel file:px-3 file:text-[13px] file:text-fg file:transition-colors hover:file:bg-panel-2"
        />
        {importSkills.isPending && <p role="status" className="text-[13px] text-muted">{t('importing')}</p>}
        {problem && <p role="alert" className="ui-reveal text-[13px] text-bad">{problem}</p>}
        {importSkills.isError && <p role="alert" className="ui-reveal text-[13px] text-bad">{importSkills.error.message}</p>}
        {results && (
          <div role="status" className="ui-reveal flex flex-col gap-2">
            <p className="text-[13px]">{t('summary', { total: results.length, created, skipped: results.length - created })}</p>
            <ul className="flex max-h-64 flex-col gap-1.5 overflow-y-auto">
              {results.map((item, index) => (
                <li key={index} className="flex flex-wrap items-center gap-2 text-[13px]">
                  <Badge tone={item.status === 'created' ? 'ok' : 'warn'}>{item.status === 'created' ? t('created') : t('skipped')}</Badge>
                  <span className="break-all font-medium">{item.name}</span>
                  {item.reason && <span className="text-xs text-dim">{skipReason(item.reason, t)}</span>}
                </li>
              ))}
            </ul>
          </div>
        )}
        <DialogFooter>
          <Button variant={results ? 'primary' : 'secondary'} onClick={onDone}>{results ? t('done') : tc('cancel')}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
