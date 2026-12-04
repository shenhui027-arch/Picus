import { AlertTriangle, CheckCircle2, ExternalLink, FileText } from 'lucide-react';
import { useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { Badge, BlockError, Button, buttonClass, Dialog, DialogContent, DialogFooter, Spinner } from '../../ui';
import { cx } from '../../ui/cx';
import { usePageTemplates } from '../reports/api';
import { ConvertReportError, useConvertConversationReport } from './api';
import { PageArtifactCard } from './PageCard';

interface ConvertReportFormProps {
  conversationId: string;
  messageId?: number;
  defaultTemplateKey?: string;
  language: string;
}

export function ConvertReportDialog({
  open,
  onOpenChange,
  ...form
}: ConvertReportFormProps & {
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const { t } = useTranslation('assistant');
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent
        size="lg"
        title={t('convert.title')}
        description={form.messageId ? t('convert.descriptionTurn') : t('convert.descriptionConversation')}
      >
        <ConvertReportForm {...form} onClose={() => onOpenChange(false)} />
      </DialogContent>
    </Dialog>
  );
}

function ConvertReportForm({
  conversationId,
  messageId,
  defaultTemplateKey,
  language,
  onClose,
}: ConvertReportFormProps & { onClose: () => void }) {
  const { t } = useTranslation('assistant');
  const { t: tReports } = useTranslation('reports');
  const templates = usePageTemplates(true, 'assistant');
  const convert = useConvertConversationReport(conversationId);
  const [selectedKey, setSelectedKey] = useState(defaultTemplateKey ?? '');
  const radioRefs = useRef<(HTMLButtonElement | null)[]>([]);
  const items = templates.data?.items ?? [];
  const activeKey = items.find(tpl => tpl.key === selectedKey)?.key ?? items[0]?.key ?? '';
  const receipt = convert.data;
  const issues = convert.error instanceof ConvertReportError ? convert.error.issues : [];
  const errMessage = convert.error?.message;

  function handleSubmit() {
    if (!activeKey || convert.isPending) return;
    convert.mutate({ template_key: activeKey, message_id: messageId, language });
  }

  return receipt ? (
    <div className="flex flex-col gap-3">
      <div className="flex items-center gap-2 rounded-lg border border-ok/30 bg-ok-soft px-3 py-2 text-xs text-ok">
        <CheckCircle2 size={14} className="shrink-0" aria-hidden />
        <span>{t('convert.success')}</span>
      </div>
      <PageArtifactCard receipt={receipt} />
      <DialogFooter>
        <Button variant="ghost" onClick={onClose}>
          {t('convert.close')}
        </Button>
        <Link
          to={receipt.path}
          onClick={onClose}
          className={buttonClass({ variant: 'primary' })}
        >
          <span>{t('pages.open')}</span>
          <ExternalLink size={13} aria-hidden />
        </Link>
      </DialogFooter>
    </div>
  ) : (
    <div className="flex flex-col gap-3">
      {templates.isPending ? (
        <div className="flex items-center gap-2 py-6 text-xs text-muted">
          <Spinner size={14} />
          <span>{t('convert.loadingTemplates')}</span>
        </div>
      ) : templates.isError ? (
        <BlockError message={t('convert.templatesFailed')} onRetry={() => void templates.refetch()} />
      ) : (
        <div
          role="radiogroup"
          aria-label={t('convert.selectTemplate')}
          className="grid max-h-72 grid-cols-1 gap-2 overflow-y-auto pr-0.5 sm:grid-cols-2"
        >
          {items.map((tpl, idx) => {
            const active = activeKey === tpl.key;
            const name = tReports(`templates.titles.${tpl.key}`, { defaultValue: tpl.title || tpl.key });
            const summary = tReports(`templates.summaries.${tpl.key}`, { defaultValue: '' });
            const entrypoint = tpl.entrypoints?.[0];
            return (
              <button
                key={tpl.key}
                ref={el => {
                  radioRefs.current[idx] = el;
                }}
                type="button"
                role="radio"
                aria-checked={active}
                tabIndex={active ? 0 : -1}
                onClick={() => setSelectedKey(tpl.key)}
                onKeyDown={e => {
                  if (!['ArrowLeft', 'ArrowRight', 'ArrowUp', 'ArrowDown'].includes(e.key)) return;
                  e.preventDefault();
                  const nextIdx = (idx + (e.key === 'ArrowRight' || e.key === 'ArrowDown' ? 1 : -1) + items.length) % items.length;
                  setSelectedKey(items[nextIdx].key);
                  radioRefs.current[nextIdx]?.focus();
                }}
                className={cx(
                  'flex flex-col gap-1 rounded-xl border p-3 text-left motion-fast transition-colors',
                  active
                    ? 'border-accent-fg bg-accent-soft/50'
                    : 'border-line bg-bg/50 hover:border-line-strong hover:bg-panel-2/50',
                )}
              >
                <div className="flex items-center justify-between gap-2">
                  <span className="inline-flex min-w-0 items-center gap-1.5 text-[13px] font-medium text-fg">
                    <FileText size={13} className={active ? 'text-accent-fg' : 'text-dim'} aria-hidden />
                    <span className="truncate">{name}</span>
                  </span>
                  {entrypoint && <Badge tone="neutral">{tReports(`templates.entrypoints.${entrypoint}`, { defaultValue: entrypoint })}</Badge>}
                </div>
                {summary && (
                  <p className="m-0 line-clamp-2 text-[11.5px] leading-4 text-muted">{summary}</p>
                )}
              </button>
            );
          })}
        </div>
      )}

      {(errMessage || issues.length > 0) && (
        <div role="alert" className="rounded-lg border border-bad-line bg-bad-soft px-3 py-2 text-xs text-bad-text">
          {errMessage && <p className="m-0 font-medium">{errMessage}</p>}
          {issues.length > 0 && (
            <ul className="m-0 mt-1 flex list-none flex-col gap-0.5 p-0 text-[11px]">
              {issues.map((iss, idx) => (
                <li key={`${iss.code}-${idx}`} className="flex items-start gap-1.5">
                  <AlertTriangle size={12} className="mt-0.5 shrink-0" aria-hidden />
                  <span>{iss.hint || t('convert.issueFallback')}</span>
                </li>
              ))}
            </ul>
          )}
        </div>
      )}

      <DialogFooter>
        <Button variant="ghost" onClick={onClose}>
          {t('convert.cancel')}
        </Button>
        <Button
          variant="primary"
          disabled={!activeKey || convert.isPending}
          onClick={handleSubmit}
        >
          {convert.isPending && <Spinner size={13} />}
          <span>{convert.isPending ? t('convert.generating') : t('convert.submit')}</span>
        </Button>
      </DialogFooter>
    </div>
  );
}
