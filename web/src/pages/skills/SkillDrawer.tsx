import { Copy, Download, Pencil, Trash2 } from 'lucide-react';
import { useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useNavigate } from 'react-router';
import { ApiError } from '../../lib/api';
import { formatNumber, formatRecent } from '../../lib/format';
import { useMe } from '../../lib/session';
import { Badge, Button, ConfirmDialog, Drawer, EmptyState, IconButton, Switch } from '../../ui';
import { useTimezone } from '../incidents/time';
import { MarkdownView } from '../knowledge/MarkdownView';
import { downloadSkill, useSkill, useSkillAction, type Skill } from './api';
import { FindingList, FromChangeBadge, SourceTag, StateText, ToolTags, useCategoryLabel, useIsAdmin } from './parts';
import { SkillTools } from './SkillTools';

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
  const toggle = useSkillAction(skill.name);
  const enabled = toggle.isPending ? toggle.variables === 'enable' : skill.enabled;
  const displayTitle = skill.display_title || skill.title || skill.name;
  return (
    <label className="inline-flex items-center gap-2">
      <Switch
        checked={enabled}
        disabled={toggle.isPending}
        aria-label={t('enableNamed', { name: displayTitle })}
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

function AttachedFiles({ files }: { files: string[] }) {
  const { t } = useTranslation('skills', { keyPrefix: 'drawer' });
  const { t: tc } = useTranslation('skills');
  if (files.length === 0) return null;
  const groups = [
    { key: 'scripts', label: 'scripts/', mono: true, items: files.filter(file => file.startsWith('scripts/')) },
    { key: 'references', label: 'references/', mono: true, items: files.filter(file => file.startsWith('references/')) },
    { key: 'assets', label: 'assets/', mono: true, items: files.filter(file => file.startsWith('assets/')) },
    {
      key: 'other',
      label: t('otherFiles'),
      mono: false,
      items: files.filter(file => !file.startsWith('scripts/') && !file.startsWith('references/') && !file.startsWith('assets/')),
    },
  ].filter(group => group.items.length > 0);

  return (
    <section className="flex flex-col gap-2">
      <h3 className="text-xs font-medium text-dim">{tc('files')}</h3>
      <div className="flex flex-col divide-y divide-panel-2 rounded-lg border border-line bg-bg/40">
        {groups.map(group => (
          <div key={group.key} className="flex flex-col gap-1.5 px-3.5 py-2.5">
            <span className={`text-[11px] text-dim ${group.mono ? 'font-mono' : 'font-medium'}`}>{group.label}</span>
            <ul className="m-0 flex list-none flex-wrap gap-1.5 p-0 font-mono text-xs leading-5">
              {group.items.map(file => (
                <li key={file} className="max-w-full truncate rounded bg-panel-2 px-2 py-0.5 text-code-fg">{file}</li>
              ))}
            </ul>
          </div>
        ))}
      </div>
    </section>
  );
}

function Actions({ skill, isAdmin, onError }: { skill: Skill; isAdmin: boolean; onError: (message: string) => void }) {
  const { t } = useTranslation('skills', { keyPrefix: 'drawer' });
  const { t: tc } = useTranslation('skills');
  const navigate = useNavigate();
  const action = useSkillAction(skill.name);
  const [confirming, setConfirming] = useState(false);
  const [downloading, setDownloading] = useState(false);
  const isUser = skill.source === 'user';
  const displayTitle = skill.display_title || skill.title || skill.name;

  function copy() {
    onError('');
    action.mutate('copy', {
      onSuccess: result => { if (result) void navigate(`/skills/${encodeURIComponent(result.name)}`); },
      onError: problem => onError(problem.message),
    });
  }

  async function downloadOne() {
    if (downloading) return;
    onError('');
    setDownloading(true);
    try {
      await downloadSkill(skill.name);
    } catch (problem) {
      onError(problem instanceof Error ? problem.message : t('downloadFailed'));
    } finally {
      setDownloading(false);
    }
  }

  return (
    <>
      {isAdmin && isUser && <IconButton label={t('edit')} onClick={() => void navigate(`/skills/${encodeURIComponent(skill.name)}/edit`)}><Pencil size={15} aria-hidden /></IconButton>}
      {isAdmin && <IconButton label={isUser ? t('copy') : tc('copyReadonly')} disabled={action.isPending} onClick={copy}><Copy size={15} aria-hidden /></IconButton>}
      <IconButton label={tc('download')} disabled={downloading} onClick={() => void downloadOne()}><Download size={15} aria-hidden /></IconButton>
      {isAdmin && isUser && <IconButton tone="danger" label={t('remove')} onClick={() => { action.reset(); setConfirming(true); }}><Trash2 size={15} aria-hidden /></IconButton>}
      {isAdmin && isUser && (
        <ConfirmDialog
          open={confirming} onOpenChange={next => { if (!next) { action.reset(); setConfirming(false); } }}
          title={t('removeTitle', { name: displayTitle })} confirm={t('removeConfirm')}
          pending={action.isPending} error={action.isError && action.variables === 'delete' ? action.error.message : undefined}
          onConfirm={() => action.mutate('delete', { onSuccess: () => { setConfirming(false); void navigate('/skills', { replace: true }); } })}
        >
          {t('removeText')}
        </ConfirmDialog>
      )}
    </>
  );
}

/** One skill in full: what it is for, its bundled files, warnings, body, and what can be done with it. */
export function SkillDrawer({ name, open, onClose }: { name: string; open: boolean; onClose: () => void }) {
  const { t } = useTranslation('skills', { keyPrefix: 'drawer' });
  const { t: tc } = useTranslation('skills');
  const categoryLabel = useCategoryLabel();
  const skill = useSkill(name, open);
  const isAdmin = useIsAdmin();
  const meRole = useMe().data?.role;
  const canViewRevision = meRole === 'admin' || meRole === 'operator';
  const timezone = useTimezone();
  const data = skill.isError ? undefined : skill.data;
  const [prev, setPrev] = useState({ name, open });
  const [visit, setVisit] = useState(0);
  const [actionError, setActionError] = useState('');
  if (name !== prev.name || (open && !prev.open)) {
    setPrev({ name, open });
    setVisit(visit + 1);
    setActionError('');
  } else if (open !== prev.open) {
    setPrev({ name, open });
  }
  const missing = skill.error instanceof ApiError && skill.error.status === 404;
  const scopeKey = data ? `${data.name}-${visit}` : String(visit);
  const displayTitle = data ? data.display_title || data.title || data.name : '';

  const drawerTitle: ReactNode = skill.isError ? (
    missing ? t('notFoundTitle') : tc('list.loadFailed')
  ) : data ? (
    <span className="flex flex-wrap items-baseline gap-x-2 gap-y-0.5">
      <span>{displayTitle}</span>
      {displayTitle !== data.name && <code className="font-mono text-xs font-normal text-dim">{data.name}</code>}
    </span>
  ) : (
    <code className="font-mono text-sm font-normal text-muted">{name}</code>
  );

  return (
    <Drawer
      open={open} onClose={onClose} width="w-[min(720px,100vw)]"
      title={drawerTitle}
      meta={data && (
        <span className="flex flex-wrap items-center gap-2.5 text-xs">
          <SourceTag source={data.source} />
          <FromChangeBadge revision={data.change_revision} />
          {data.overrides_builtin && <Badge tone="neutral">{tc('overridesBuiltin')}</Badge>}
          {isAdmin ? <EnableSwitch key={scopeKey} skill={data} onError={setActionError} /> : <StateText skill={data} />}
          {(data.change_revision ?? 0) > 0 && canViewRevision && (
            <Link to={`/change-skills/${data.change_revision}`} className="text-accent-fg hover:underline">
              {tc('source.viewRevision')}
            </Link>
          )}
        </span>
      )}
      actions={data && <Actions key={scopeKey} skill={data} isAdmin={isAdmin} onError={setActionError} />}
    >
      {skill.isError ? (
        <EmptyState tone="bad" title={missing ? t('notFoundTitle') : tc('list.loadFailed')} action={missing ? <Button size="sm" onClick={onClose}>{t('close')}</Button> : <Button size="sm" onClick={() => void skill.refetch()}>{tc('retry')}</Button>}>
          {missing ? t('notFoundBody') : skill.error.message}
        </EmptyState>
      ) : data ? (
        <div key={data.name} className="ui-swap flex flex-col gap-5 px-6 py-5">
          <p className="text-sm leading-6 text-fg">{data.display_description || data.description}</p>
          {actionError && <p role="alert" className="ui-reveal text-[13px] text-bad">{actionError}</p>}
          <dl className="m-0 grid grid-cols-2 gap-4 rounded-lg border border-line bg-bg/40 px-4 py-3 sm:grid-cols-3">
            <Fact label={t('category')}>{data.category ? categoryLabel(data.category) : <span className="text-dim">{t('uncategorized')}</span>}</Fact>
            <Fact label={t('uses')}><span className="tabular-nums">{formatNumber(data.uses)}</span></Fact>
            <Fact label={t('lastUsed')}>{data.last_used_at ? <span className="tabular-nums">{formatRecent(data.last_used_at, timezone)}</span> : <span className="text-dim">{t('never')}</span>}</Fact>
          </dl>
          {data.tools.length > 0 && (
            <section className="flex flex-col gap-2">
              <h3 className="text-xs font-medium text-dim">{t('suggestedTools')}</h3>
              <ToolTags tools={data.tools} />
            </section>
          )}
          <SkillTools key={scopeKey} skill={data} isAdmin={isAdmin} />
          <AttachedFiles files={data.files} />
          {data.findings && data.findings.length > 0 && <FindingList findings={data.findings} />}
          <section className="flex flex-col gap-2 border-t border-panel-2 pt-5">
            <h3 className="sr-only">{t('body')}</h3>
            {data.instructions ? <div className="max-w-[68ch]"><MarkdownView body={data.instructions} /></div> : <p className="text-[13px] text-muted">{t('noBody')}</p>}
          </section>
        </div>
      ) : (
        <div aria-hidden className="flex flex-col gap-3 px-6 py-5">
          {['w-3/4', 'w-full', 'w-5/6', 'w-2/3', 'w-full', 'w-1/2'].map((width, index) => (
            <span key={index} className={`ui-skeleton h-3.5 ${width} rounded`} />
          ))}
        </div>
      )}
    </Drawer>
  );
}
