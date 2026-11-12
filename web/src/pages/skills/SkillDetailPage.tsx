import { useState } from 'react';
import { Link, useNavigate, useParams } from 'react-router';
import { ApiError } from '../../lib/api';
import { Button, EmptyState, Page, Panel } from '../../ui';
import { MarkdownView } from '../knowledge/MarkdownView';
import { formatTime, useTimezone } from '../incidents/time';
import { downloadExport, useSkill, useSkillAction, type Skill } from './api';
import { SourceTag, StateText, ToolTags, useCanOperate } from './parts';
import { strings as s } from './strings';

function Actions({ skill }: { skill: Skill }) {
  const navigate = useNavigate();
  const action = useSkillAction(skill.id);
  const [confirming, setConfirming] = useState(false);
  const [exportError, setExportError] = useState('');

  function run(name: 'enable' | 'disable' | 'copy' | 'delete') {
    action.mutate(name, {
      onSuccess: result => {
        if (name === 'delete') void navigate('/skills', { replace: true });
        if (name === 'copy' && result) void navigate(`/skills/${result.id}`);
      },
    });
  }

  async function exportOne() {
    setExportError('');
    try {
      await downloadExport([skill.id]);
    } catch (error) {
      setExportError(error instanceof Error ? error.message : s.exportFailedShort);
    }
  }

  return (
    <div className="flex flex-col gap-2">
      {skill.builtin && <p className="text-[13px] text-muted">{s.builtinNotice}</p>}
      {confirming ? (
        <div className="flex flex-wrap items-center gap-2">
          <span className="text-[13px] text-muted">{s.confirmRemove(skill.name)}</span>
          <Button size="sm" variant="danger" aria-label={s.confirmRemoveLabel} disabled={action.isPending} onClick={() => run('delete')}>{s.confirmRemoveButton}</Button>
          <Button size="sm" variant="ghost" onClick={() => setConfirming(false)}>{s.cancel}</Button>
        </div>
      ) : (
        <div className="flex flex-wrap gap-2">
          <Button aria-label={skill.enabled ? s.disableLabel : s.enableLabel} disabled={action.isPending} onClick={() => run(skill.enabled ? 'disable' : 'enable')}>{skill.enabled ? s.disable : s.enable}</Button>
          {!skill.builtin && <Button aria-label={s.editLabel} onClick={() => void navigate(`/skills/${skill.id}/edit`)}>{s.edit}</Button>}
          <Button aria-label={s.copyLabel} disabled={action.isPending} onClick={() => run('copy')}>{s.copy}</Button>
          <Button aria-label={s.exportOneLabel} onClick={() => void exportOne()}>{s.exportOne}</Button>
          {!skill.builtin && <Button aria-label={s.removeLabel} variant="ghost" onClick={() => setConfirming(true)}>{s.remove}</Button>}
        </div>
      )}
      {action.isError && <p role="alert" className="text-[13px] text-bad">{action.error.message}</p>}
      {exportError && <p role="alert" className="text-[13px] text-bad">{exportError}</p>}
    </div>
  );
}

export function SkillDetailPage() {
  const { id } = useParams();
  const skill = useSkill(id);
  const canOperate = useCanOperate();
  const timezone = useTimezone();

  const back = <Link to="/skills" aria-label={s.backToListLabel} className="text-[13px] text-accent-fg hover:underline">{s.backToList}</Link>;

  if (skill.isPending) return <Page>{back}<EmptyState title={s.loadingOne} /></Page>;
  if (skill.isError) {
    const missing = skill.error instanceof ApiError && skill.error.status === 404;
    return (
      <Page>
        {back}
        <div className="rounded-[10px] border border-line bg-panel">
          <EmptyState tone="bad" title={missing ? s.notFoundTitle : s.loadFailed} action={missing ? undefined : <Button onClick={() => void skill.refetch()}>{s.retry}</Button>}>
            {missing ? s.notFoundBody : skill.error.message}
          </EmptyState>
        </div>
      </Page>
    );
  }

  const data = skill.data;
  return (
    <Page>
      {back}
      <header className="flex flex-col gap-2">
        <div className="flex flex-wrap items-center gap-2.5">
          <h1 className="min-w-0 break-words text-xl font-semibold leading-7">{data.name}</h1>
          <SourceTag builtin={data.builtin} />
          <StateText skill={data} />
        </div>
        <p className="text-[13px] leading-5 text-muted">{data.description}</p>
        <dl className="flex flex-wrap gap-x-6 gap-y-1 text-xs text-dim">
          <div className="flex gap-1.5"><dt>{s.category}</dt><dd className="text-muted">{data.category || s.uncategorized}</dd></div>
          <div className="flex gap-1.5"><dt>{s.owner}</dt><dd className="text-muted">{data.owner}</dd></div>
          <div className="flex gap-1.5"><dt>{s.uses}</dt><dd className="text-muted">{data.uses}</dd></div>
          <div className="flex gap-1.5"><dt>{s.lastUsed}</dt><dd className="text-muted">{data.last_used_at ? formatTime(data.last_used_at, timezone) : s.neverUsed}</dd></div>
        </dl>
        {data.tools.length > 0 && (
          <div className="flex flex-col gap-1">
            <span className="text-xs text-dim">{s.suggestedTools}</span>
            <ToolTags tools={data.tools} />
          </div>
        )}
        {canOperate && <Actions skill={data} />}
      </header>
      <Panel title={s.body}>
        <div className="px-4 py-3">
          {data.instructions ? <MarkdownView body={data.instructions} /> : <p className="text-[13px] text-muted">{s.noBody}</p>}
        </div>
      </Panel>
    </Page>
  );
}
