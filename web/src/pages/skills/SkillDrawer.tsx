import { Copy, Download, Pencil, Trash2 } from 'lucide-react';
import { useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { useNavigate } from 'react-router';
import { ApiError } from '../../lib/api';
import { formatNumber, formatRecent } from '../../lib/format';
import { Button, ConfirmDialog, Drawer, EmptyState, IconButton, Switch } from '../../ui';
import { useTimezone } from '../incidents/time';
import { MarkdownView } from '../knowledge/MarkdownView';
import { downloadExport, useSkill, useSkillAction, type Skill } from './api';
import { SourceTag, StateText, ToolTags, useCategoryLabel, useIsAdmin } from './parts';

function Fact({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="flex min-w-0 flex-col gap-0.5">
      <dt className="text-xs text-dim">{label}</dt>
      <dd className="m-0 truncate text-[13px]">{children}</dd>
    </div>
  );
}

function EnableSwitch({ skill, onError }: { skill: Skill; onError: (message: string) => void }) {
  const { t } = useTranslation('skills', { keyPrefix: 'drawer' });
  const { t: tc } = useTranslation('skills');
  const toggle = useSkillAction(skill.id);
  const enabled = toggle.isPending ? toggle.variables === 'enable' : skill.enabled;
  return (
    <label className="inline-flex items-center gap-2">
      <Switch
        checked={enabled}
        disabled={toggle.isPending}
        aria-label={t('enableNamed', { name: skill.display_name || skill.name })}
        onCheckedChange={next => {
          if (toggle.isPending) return;
          onError('');
          toggle.mutate(next ? 'enable' : 'disable', { onError: problem => onError(problem.message) });
        }}
      />
      <span className={`motion-fast transition-colors ${enabled ? 'text-ok' : 'text-dim'}`}>{enabled ? tc('state.enabled') : tc('state.disabled')}</span>
    </label>
  );
}

function Actions({ skill, onError }: { skill: Skill; onError: (message: string) => void }) {
  const { t } = useTranslation('skills', { keyPrefix: 'drawer' });
  const navigate = useNavigate();
  const action = useSkillAction(skill.id);
  const [confirming, setConfirming] = useState(false);
  const [exporting, setExporting] = useState(false);

  function copy() {
    onError('');
    action.mutate('copy', { onSuccess: result => { if (result) void navigate(`/skills/${result.id}`); }, onError: problem => onError(problem.message) });
  }
  async function exportOne() {
    if (exporting) return;
    onError('');
    setExporting(true);
    try {
      await downloadExport([skill.id]);
    } catch (problem) {
      onError(problem instanceof Error ? problem.message : t('exportFailed'));
    } finally {
      setExporting(false);
    }
  }

  return (
    <>
      {!skill.builtin && <IconButton label={t('edit')} onClick={() => void navigate(`/skills/${skill.id}/edit`)}><Pencil size={15} aria-hidden /></IconButton>}
      <IconButton label={skill.builtin ? t('copyBuiltin') : t('copy')} disabled={action.isPending} onClick={copy}><Copy size={15} aria-hidden /></IconButton>
      <IconButton label={t('export')} disabled={exporting} onClick={() => void exportOne()}><Download size={15} aria-hidden /></IconButton>
      {!skill.builtin && <IconButton tone="danger" label={t('remove')} onClick={() => { action.reset(); setConfirming(true); }}><Trash2 size={15} aria-hidden /></IconButton>}
      <ConfirmDialog
        open={confirming} onOpenChange={next => { if (!next) { action.reset(); setConfirming(false); } }}
        title={t('removeTitle', { name: skill.display_name || skill.name })} confirm={t('removeConfirm')}
        pending={action.isPending} error={action.isError && action.variables === 'delete' ? action.error.message : undefined}
        onConfirm={() => action.mutate('delete', { onSuccess: () => { setConfirming(false); void navigate('/skills', { replace: true }); } })}
      >
        {t('removeText')}
      </ConfirmDialog>
    </>
  );
}

/** One skill in full: what it is for, its suggested tools, its body, and (for admins) what can be done with it. */
export function SkillDrawer({ id, open, onClose }: { id: string; open: boolean; onClose: () => void }) {
  const { t } = useTranslation('skills', { keyPrefix: 'drawer' });
  const { t: tc } = useTranslation('skills');
  const categoryLabel = useCategoryLabel();
  const skill = useSkill(id);
  const isAdmin = useIsAdmin();
  const timezone = useTimezone();
  const data = skill.data;
  const [prev, setPrev] = useState({ id, open });
  const [visit, setVisit] = useState(0);
  const [actionError, setActionError] = useState('');
  if (id !== prev.id || (open && !prev.open)) {
    setPrev({ id, open });
    setVisit(visit + 1);
    setActionError('');
  } else if (open !== prev.open) {
    setPrev({ id, open });
  }
  const missing = skill.error instanceof ApiError && skill.error.status === 404;
  const scopeKey = data ? `${data.id}-${visit}` : String(visit);

  return (
    <Drawer
      open={open} onClose={onClose} width="w-[min(720px,100vw)]"
      title={(data && (data.display_name || data.name)) ?? (skill.isPending ? ' ' : t('notFoundTitle'))}
      meta={data && (
        <span className="flex items-center gap-3 text-xs">
          <SourceTag builtin={data.builtin} />
          {isAdmin ? <EnableSwitch key={scopeKey} skill={data} onError={setActionError} /> : <StateText skill={data} />}
        </span>
      )}
      actions={data && isAdmin && <Actions key={scopeKey} skill={data} onError={setActionError} />}
    >
      {skill.isPending && (
        <div aria-hidden className="flex flex-col gap-3 px-6 py-5">
          {['w-3/4', 'w-full', 'w-5/6', 'w-2/3', 'w-full', 'w-1/2'].map((width, index) => (
            <span key={index} className={`ui-skeleton h-3.5 ${width} rounded`} />
          ))}
        </div>
      )}
      {skill.isError && (
        <EmptyState tone="bad" title={missing ? t('notFoundTitle') : tc('list.loadFailed')} action={missing ? <Button size="sm" onClick={onClose}>{t('close')}</Button> : <Button size="sm" onClick={() => void skill.refetch()}>{tc('retry')}</Button>}>
          {missing ? t('notFoundBody') : skill.error.message}
        </EmptyState>
      )}
      {data && (
        <div key={data.id} className="ui-swap flex flex-col gap-5 px-6 py-5">
          <p className="text-sm leading-6 text-fg">{data.display_description || data.description}</p>
          {actionError && <p role="alert" className="ui-reveal text-[13px] text-bad">{actionError}</p>}
          <dl className="m-0 grid grid-cols-2 gap-4 rounded-lg border border-line bg-bg/40 px-4 py-3 sm:grid-cols-4">
            <Fact label={t('category')}>{data.category ? categoryLabel(data.category) : <span className="text-dim">{t('uncategorized')}</span>}</Fact>
            <Fact label={t('owner')}>{data.builtin ? tc('source.builtin') : data.owner}</Fact>
            <Fact label={t('uses')}><span className="tabular-nums">{formatNumber(data.uses)}</span></Fact>
            <Fact label={t('lastUsed')}>{data.last_used_at ? <span className="tabular-nums">{formatRecent(data.last_used_at, timezone)}</span> : <span className="text-dim">{t('never')}</span>}</Fact>
          </dl>
          {data.tools.length > 0 && (
            <section className="flex flex-col gap-2">
              <h3 className="text-xs font-medium text-dim">{t('suggestedTools')}</h3>
              <ToolTags tools={data.tools} />
            </section>
          )}
          <section className="flex flex-col gap-2 border-t border-panel-2 pt-5">
            <h3 className="sr-only">{t('body')}</h3>
            {data.instructions ? <div className="max-w-[68ch]"><MarkdownView body={data.instructions} /></div> : <p className="text-[13px] text-muted">{t('noBody')}</p>}
          </section>
        </div>
      )}
    </Drawer>
  );
}
