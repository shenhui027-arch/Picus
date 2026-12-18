import { Columns2 } from 'lucide-react';
import { useContext, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Dialog, DialogContent, Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '../../ui';
import { useToolDisplayName } from '../assistant/toolDisplay';
import { EvidenceContent } from '../evidence/EvidenceDrawer';
import type { Evidence } from './api';
import { InvestigateEvidenceContext } from './EvidenceChips';

export function CompareEvidence({ items, reportId }: { items: Evidence[]; reportId: number }) {
  const { t } = useTranslation('investigate');
  const [open, setOpen] = useState(false);
  const [pair, setPair] = useState<[string, string] | null>(null);
  const resolve = useContext(InvestigateEvidenceContext);
  const toolName = useToolDisplayName();
  const seen = new Set<string>();
  const choices = items.filter(item => {
    if (!item.ref || seen.has(item.ref)) return false;
    seen.add(item.ref);
    return true;
  });
  if (choices.length < 2) return null;
  const refs = pair && pair.every(ref => seen.has(ref)) ? pair : [choices[0].ref, choices[1].ref];
  return (
    <>
      <button type="button" aria-haspopup="dialog" onClick={() => setOpen(true)}
        className="motion-fast mb-1 inline-flex min-h-7 items-center gap-1 rounded px-1.5 text-xs font-medium text-accent-fg transition-colors hover:bg-accent-soft">
        <Columns2 size={14} aria-hidden />{t('compare.title')}
      </button>
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent size="xl" className="investigation-dialog investigation-compare" title={`${t('compare.title')} · ${t('panel.reportTitle', { id: reportId })}`}>
          <div className="investigation-dialog-body ui-scroll grid min-w-0 grid-cols-1 divide-y divide-line md:grid-cols-2 md:divide-x md:divide-y-0">
            {refs.map((ref, index) => {
              const record = resolve(ref);
              return (
                <section key={index} className="flex min-w-0 flex-col gap-3 p-4 sm:p-5">
                  <Select value={ref} onValueChange={next => {
                    if (next === refs[1 - index]) setPair([refs[1], refs[0]]);
                    else setPair(index === 0 ? [next, refs[1]] : [refs[0], next]);
                  }}>
                    <SelectTrigger aria-label={t('compare.source', { n: index + 1 })}><SelectValue /></SelectTrigger>
                    <SelectContent>
                      {choices.map(choice => (
                        <SelectItem key={choice.ref} value={choice.ref}>
                          {choice.ref} · {toolName(choice.tool)}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                  {record ? <EvidenceContent key={`${ref}:${record.stepId}:${!!record.loadFull}`} item={record} /> : <span className="text-sm text-muted">{t('stepMissing')}</span>}
                </section>
              );
            })}
          </div>
        </DialogContent>
      </Dialog>
    </>
  );
}
