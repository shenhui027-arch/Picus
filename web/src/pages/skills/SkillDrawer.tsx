import { Copy, Download, Pencil, Trash2 } from 'lucide-react';
import { useState, type ReactNode } from 'react';
import { useNavigate } from 'react-router';
import { ApiError } from '../../lib/api';
import { Button, EmptyState } from '../../ui';
import { Drawer } from '../../ui/Drawer';
import { formatTime, useTimezone } from '../incidents/time';
import { MarkdownView } from '../knowledge/MarkdownView';
import { Confirm, IconButton, Switch } from '../mcp/parts';
import { downloadExport, useSkill, useSkillAction, type Skill } from './api';
import { SourceTag, StateText, ToolTags, useCanOperate } from './parts';
import { strings as s } from './strings';

function Fact({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="flex min-w-0 flex-col gap-0.5">
      <dt className="text-xs text-dim">{label}</dt>
      <dd className="m-0 truncate text-[13px]">{children}</dd>
    </div>
  );
}

function Actions({ skill, onError }: { skill: Skill; onError: (message: string) => void }) {
  const navigate = useNavigate();
  const action = useSkillAction(skill.id);
  const [confirming, setConfirming] = useState(false);

  function copy() {
    onError('');
    action.mutate('copy', { onSuccess: result => { if (result) void navigate(`/skills/${result.id}`); }, onError: problem => onError(problem.message) });
  }
  async function exportOne() {
    onError('');
    try {
      await downloadExport([skill.id]);
    } catch (problem) {
      onError(problem instanceof Error ? problem.message : s.exportFailedShort);
    }
  }

  return (
    <>
      {!skill.builtin && <IconButton label={s.editLabel} onClick={() => void navigate(`/skills/${skill.id}/edit`)}><Pencil size={15} aria-hidden /></IconButton>}
      <IconButton label={skill.builtin ? s.copyBuiltinLabel : s.copyLabel} disabled={action.isPending} onClick={copy}><Copy size={15} aria-hidden /></IconButton>
      <IconButton label={s.exportOneLabel} onClick={() => void exportOne()}><Download size={15} aria-hidden /></IconButton>
      {!skill.builtin && <IconButton label={s.removeLabel} onClick={() => setConfirming(true)} className="hover:text-bad"><Trash2 size={15} aria-hidden /></IconButton>}
      <Confirm
        open={confirming} danger title={s.removeTitle(skill.name)} text={s.removeText} confirmLabel={s.remove}
        pending={action.isPending} error={action.isError && action.variables === 'delete' ? action.error.message : undefined}
        onClose={() => setConfirming(false)}
        onConfirm={() => action.mutate('delete', { onSuccess: () => { setConfirming(false); void navigate('/skills', { replace: true }); } })}
      />
    </>
  );
}

/** One skill in full: what it is for, its suggested tools, its body, and (for operators) what can be done with it. */
export function SkillDrawer({ id, open, onClose }: { id: string; open: boolean; onClose: () => void }) {
  const skill = useSkill(id);
  const canOperate = useCanOperate();
  const timezone = useTimezone();
  const data = skill.data;
  const toggle = useSkillAction(data?.id ?? 0);
  const enabled = toggle.isPending ? toggle.variables === 'enable' : !!data?.enabled;
  const [actionError, setActionError] = useState('');
  const missing = skill.error instanceof ApiError && skill.error.status === 404;

  return (
    <Drawer
      open={open} onClose={onClose} closeLabel={s.close} width="w-[min(720px,100vw)]"
      title={data?.name ?? (skill.isPending ? ' ' : s.notFoundTitle)}
      meta={data && (
        <span className="flex items-center gap-3 text-xs">
          <SourceTag builtin={data.builtin} />
          {canOperate ? (
            <label className="inline-flex items-center gap-2">
              <Switch checked={enabled} label={s.enabledLabel(data.name)} blocked={toggle.isPending} onChange={next => toggle.mutate(next ? 'enable' : 'disable')} />
              <span className={enabled ? 'text-ok' : 'text-dim'}>{enabled ? s.enabled : s.disabled}</span>
            </label>
          ) : <StateText skill={data} />}
        </span>
      )}
      actions={data && canOperate && <Actions skill={data} onError={setActionError} />}
    >
      {skill.isPending && (
        <div aria-hidden className="flex flex-col gap-3 px-6 py-5">
          {['w-3/4', 'w-full', 'w-5/6', 'w-2/3', 'w-full', 'w-1/2'].map((width, index) => (
            <span key={index} className={`h-3.5 ${width} animate-pulse rounded bg-panel-2 motion-reduce:animate-none`} />
          ))}
        </div>
      )}
      {skill.isError && (
        <EmptyState tone="bad" title={missing ? s.notFoundTitle : s.loadFailed} action={missing ? <Button size="sm" onClick={onClose}>{s.close}</Button> : <Button size="sm" onClick={() => void skill.refetch()}>{s.retry}</Button>}>
          {missing ? s.notFoundBody : skill.error.message}
        </EmptyState>
      )}
      {data && (
        <div className="flex flex-col gap-5 px-6 py-5">
          <p className="text-sm leading-6 text-fg">{data.description}</p>
          {(toggle.isError || actionError) && <p role="alert" className="text-[13px] text-bad">{actionError || toggle.error?.message}</p>}
          <dl className="m-0 grid grid-cols-4 gap-4 rounded-lg border border-line bg-bg/40 px-4 py-3">
            <Fact label={s.category}>{data.category || <span className="text-dim">{s.uncategorized}</span>}</Fact>
            <Fact label={s.owner}>{data.owner}</Fact>
            <Fact label={s.uses}><span className="tabular-nums">{data.uses}</span></Fact>
            <Fact label={s.lastUsed}>{data.last_used_at ? <span className="tabular-nums">{formatTime(data.last_used_at, timezone)}</span> : <span className="text-dim">{s.neverUsedShort}</span>}</Fact>
          </dl>
          {data.tools.length > 0 && (
            <section className="flex flex-col gap-2">
              <h3 className="text-xs font-medium text-dim">{s.suggestedTools}</h3>
              <ToolTags tools={data.tools} />
            </section>
          )}
          <section className="flex flex-col gap-2 border-t border-panel-2 pt-5">
            <h3 className="sr-only">{s.body}</h3>
            {data.instructions ? <div className="max-w-[68ch]"><MarkdownView body={data.instructions} /></div> : <p className="text-[13px] text-muted">{s.noBody}</p>}
          </section>
        </div>
      )}
    </Drawer>
  );
}
