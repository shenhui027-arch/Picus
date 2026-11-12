import { ChevronRight, Pencil, RefreshCw, Search, Trash2 } from 'lucide-react';
import { useEffect, useId, useRef, useState, type ReactNode } from 'react';
import { formatAgo, formatTime, useTimezone } from '../incidents/time';
import { Button, EmptyState, StatusPill } from '../../ui';
import { Drawer } from '../../ui/Drawer';
import { useServerTools, useUpdateTool, type KindSource, type McpServer, type McpTool, type ToolKind } from './api';
import { addressOf, statusOf, transportLabel, type ServerActions } from './server';
import { Confirm, CopyButton, Expand, IconButton, SkeletonRows, Switch, Tag, ease, easeBase } from './parts';
import { s } from './strings';
import { labelOf, paramsOf, sentencesOf, summaryOf } from './text';

const sourceLabel: Record<KindSource, string> = { annotation: s.sourceAnnotation, manual: s.sourceManual, default: s.sourceDefault };

/**
 * The description after its first sentence (the row already shows that one), as short paragraphs, one per
 * sentence; a sentence that opens with a short heading shows it as one.
 */
function Description({ text }: { text: string }) {
  const sentences = sentencesOf(text).slice(1);
  if (sentences.length === 0) return null;
  return (
    <div className="flex max-w-[62ch] flex-col gap-2 text-[13px] leading-[22px] text-muted">
      {sentences.map((sentence, index) => {
        const labelled = labelOf(sentence);
        return labelled ? (
          <p key={index}><span className="mr-1.5 font-medium text-fg">{labelled.label}</span>{labelled.rest}</p>
        ) : (
          <p key={index}>{sentence}</p>
        );
      })}
    </div>
  );
}

function Params({ schema }: { schema: unknown }) {
  const params = paramsOf(schema);
  if (params.length === 0) return null;
  const th = 'px-3 py-1.5 text-left font-medium';
  return (
    <section className="flex flex-col gap-2">
      <h4 className="text-xs font-medium text-dim">{s.params}</h4>
      <div className="overflow-x-auto rounded-lg border border-line">
        <table className="w-full border-collapse text-xs leading-5">
          <thead className="bg-panel-2/50 text-dim">
            <tr><th className={th}>{s.paramName}</th><th className={th}>{s.paramType}</th><th className={th}><span className="sr-only">{s.paramRequired}</span></th><th className={th}>{s.paramDescription}</th></tr>
          </thead>
          <tbody>
            {params.map(param => (
              <tr key={param.name} className="border-t border-line align-top">
                <td className="whitespace-nowrap px-3 py-2 font-mono text-fg">{param.name}</td>
                <td className="px-3 py-2 font-mono text-dim">{param.type}</td>
                <td className="whitespace-nowrap px-3 py-2">{param.required ? <span className="text-accent-text">{s.required}</span> : <span className="text-dim">{s.optional}</span>}</td>
                <td className="min-w-[200px] px-3 py-2 text-muted">{param.description}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </section>
  );
}

/** Two buttons that read as one control: the tool's read / write marking. */
function KindPicker({ value, disabled, onPick }: { value: ToolKind; disabled: boolean; onPick: (kind: ToolKind) => void }) {
  const option = (kind: ToolKind, label: string) => (
    <button
      type="button" aria-pressed={value === kind} disabled={disabled} onClick={() => { if (value !== kind) onPick(kind); }}
      className={`h-6 rounded-[5px] px-2.5 text-xs font-medium transition-[background-color,color] ${ease} disabled:cursor-not-allowed
        ${value === kind ? (kind === 'write' ? 'bg-warn-soft text-warn' : 'bg-ok-soft text-ok') : 'text-muted hover:text-fg'}`}
    >
      {label}
    </button>
  );
  return (
    <span role="group" aria-label={s.marking} className="inline-flex rounded-md border border-line-strong bg-bg p-0.5">
      {option('read', s.kindRead)}
      {option('write', s.kindWrite)}
    </span>
  );
}

function ToolRow({ serverID, tool, admin, expanded, onToggle }: { serverID: number; tool: McpTool; admin: boolean; expanded: boolean; onToggle: () => void }) {
  const timezone = useTimezone();
  const update = useUpdateTool(serverID, tool.id);
  const [confirming, setConfirming] = useState(false);
  const panelID = useId();
  const row = useRef<HTMLLIElement>(null);

  // Once opened, bring as much of the row into view as fits, after its height has settled.
  useEffect(() => {
    if (!expanded) return;
    const timer = window.setTimeout(() => {
      const item = row.current;
      const scroller = item?.closest<HTMLElement>('[data-drawer-body]');
      if (!item || !scroller) return;
      const box = item.getBoundingClientRect();
      const view = scroller.getBoundingClientRect();
      const overflow = box.bottom - view.bottom + 12;
      if (overflow > 0) scroller.scrollBy({ top: Math.min(overflow, box.top - view.top - 8), behavior: matchMedia('(prefers-reduced-motion: reduce)').matches ? 'auto' : 'smooth' });
    }, 240);
    return () => window.clearTimeout(timer);
  }, [expanded]);
  // While a change is on its way, show where it is going, so the switch answers at once.
  const shown = update.isPending ? { ...tool, ...update.variables } : tool;
  const write = shown.kind === 'write';

  function pick(kind: ToolKind) {
    // Marking a write tool read-only lets the agent call it directly, so it needs a deliberate second step.
    if (kind === 'read') setConfirming(true);
    else update.mutate({ enabled: tool.enabled, kind });
  }

  return (
    <li ref={row} className={`border-t border-panel-2 transition-colors ${easeBase} ${expanded ? 'bg-bg/40' : ''}`}>
      <div className={`flex items-center gap-3 pr-5 transition-colors ${ease} ${expanded ? '' : 'hover:bg-panel-2/40'}`}>
        <button
          type="button" aria-expanded={expanded} aria-controls={panelID} onClick={onToggle}
          className="flex min-w-0 flex-1 items-center gap-2.5 rounded-md py-2.5 pl-4 text-left focus-visible:-outline-offset-2"
        >
          <ChevronRight size={15} aria-hidden className={`shrink-0 text-dim transition-transform ${easeBase} ${expanded ? 'rotate-90' : ''}`} />
          <span className="flex min-w-0 flex-1 flex-col">
            <span className={`truncate font-mono text-[13px] font-medium leading-5 ${write ? 'text-muted' : 'text-fg'}`}>{tool.name}</span>
            <span className={`text-xs leading-[18px] transition-colors ${easeBase} ${expanded ? 'text-[13px] leading-5 text-fg' : 'truncate text-dim'}`}>{summaryOf(tool.description) || s.noDescription}</span>
          </span>
        </button>
        <Tag tone={write ? 'warn' : 'quiet'}>{write ? s.kindWrite : s.kindRead}</Tag>
        <Switch
          checked={shown.enabled && !write} label={s.enableTool(tool.name)} blocked={!admin || write || update.isPending}
          hint={write ? s.writeBlocked : undefined} onChange={enabled => update.mutate({ enabled, kind: tool.kind })}
        />
      </div>
      <Expand open={expanded} id={panelID}>
        <div role="region" aria-label={s.toolDetails(tool.name)} className="flex flex-col gap-4 pb-5 pl-[42px] pr-5 pt-1">
          <Description text={tool.description} />
          <Params schema={tool.schema} />
          <div className="flex flex-wrap items-center gap-x-3 gap-y-2 border-t border-panel-2 pt-3 text-xs text-dim">
            <span className="font-medium">{s.marking}</span>
            {admin ? <KindPicker value={shown.kind} disabled={update.isPending} onPick={pick} /> : <Tag tone={write ? 'warn' : 'neutral'}>{write ? s.kindWrite : s.kindRead}</Tag>}
            <span>{s.sourceOf(sourceLabel[tool.kind_source])}</span>
            {tool.last_called_at && <span className="ml-auto" title={formatTime(tool.last_called_at, timezone)}>{s.lastToolCall(formatAgo(tool.last_called_at))}</span>}
          </div>
          {update.isError && <p role="alert" className="text-xs text-bad">{update.error.message}</p>}
        </div>
      </Expand>
      <Confirm
        open={confirming} title={s.confirmReadTitle(tool.name)} text={s.confirmReadText} confirmLabel={s.confirmRead} pending={update.isPending}
        onClose={() => setConfirming(false)}
        onConfirm={() => update.mutate({ enabled: tool.enabled, kind: 'read' }, { onSuccess: () => setConfirming(false) })}
      />
    </li>
  );
}

function Tools({ server, admin }: { server: McpServer; admin: boolean }) {
  const tools = useServerTools(server.id);
  const [expanded, setExpanded] = useState<number | null>(null);
  const [query, setQuery] = useState('');
  const [onlyWrite, setOnlyWrite] = useState(false);
  const items = tools.data?.items ?? [];
  const writeCount = items.filter(tool => tool.kind === 'write').length;
  const needle = query.trim().toLowerCase();
  const shown = items.filter(tool => (!onlyWrite || tool.kind === 'write') && (!needle || `${tool.name} ${tool.description}`.toLowerCase().includes(needle)));
  const filterable = items.length > 6;

  return (
    <section aria-label={s.toolsHeading} className="flex flex-col">
      <div className="flex flex-wrap items-center gap-2 px-5 pb-2.5 pt-4">
        <h3 className="text-[13px] font-semibold">{s.toolsHeading}</h3>
        <span className="text-xs tabular-nums text-dim">{tools.data ? tools.data.total : server.tool_count}</span>
        {writeCount > 0 && <Tag tone="warn" title={s.writeCountLabel(writeCount)}>{s.writeCount(writeCount)}</Tag>}
        {filterable && (
          <div className="ml-auto flex items-center gap-2">
            <label className={`flex h-7 w-[180px] items-center gap-1.5 rounded-md border border-line-strong bg-bg px-2 transition-[border-color] ${ease} focus-within:border-accent-fg/60`}>
              <Search size={13} aria-hidden className="shrink-0 text-dim" />
              <span className="sr-only">{s.toolSearchLabel}</span>
              <input
                type="search" value={query} onChange={event => setQuery(event.target.value)} placeholder={s.toolSearchPlaceholder}
                className="min-w-0 flex-1 border-0 bg-transparent text-xs text-fg outline-none placeholder:text-dim"
              />
            </label>
            <button
              type="button" aria-pressed={onlyWrite} onClick={() => setOnlyWrite(!onlyWrite)}
              className={`h-7 rounded-md border px-2.5 text-xs font-medium transition-[background-color,border-color,color] ${ease}
                ${onlyWrite ? 'border-warn/40 bg-warn-soft text-warn' : 'border-line-strong text-muted hover:text-fg'}`}
            >
              {s.onlyWrite}
            </button>
          </div>
        )}
      </div>
      {tools.isPending && <SkeletonRows rows={4} className="border-t border-panel-2" />}
      {tools.isError && <EmptyState tone="bad" title={s.toolsFailed} action={<Button size="sm" onClick={() => void tools.refetch()}>{s.retry}</Button>}>{tools.error.message}</EmptyState>}
      {tools.data && items.length === 0 && <p className="border-t border-panel-2 px-5 py-4 text-[13px] text-muted">{admin ? s.noToolsAdmin : s.noToolsViewer}</p>}
      {items.length > 0 && shown.length === 0 && <p className="border-t border-panel-2 px-5 py-4 text-[13px] text-muted">{s.noToolMatch}</p>}
      {shown.length > 0 && (
        <ul className="m-0 list-none border-b border-panel-2 p-0">
          {shown.map(tool => (
            <ToolRow
              key={tool.id} serverID={server.id} tool={tool} admin={admin} expanded={expanded === tool.id}
              onToggle={() => setExpanded(expanded === tool.id ? null : tool.id)}
            />
          ))}
        </ul>
      )}
    </section>
  );
}

function Fact({ label, children }: { label: string; children: ReactNode }) {
  return (
    <>
      <dt className="text-dim">{label}</dt>
      <dd className="m-0 min-w-0">{children}</dd>
    </>
  );
}

/** One MCP service: how it is connected, and its tools. */
export function ServerDrawer({ open, server, admin, actions, testError, onClose }: {
  open: boolean; server: McpServer | null; admin: boolean; actions: ServerActions; testError: string; onClose: () => void;
}) {
  const timezone = useTimezone();
  const status = server ? statusOf(server) : null;
  const busy = server ? actions.testing(server) : false;
  return (
    <Drawer
      open={open} onClose={onClose} closeLabel={s.close} width="w-[min(680px,100vw)]"
      title={server?.name}
      meta={server && status && (
        <span className="flex items-center gap-2">
          <Tag>{transportLabel[server.transport]}</Tag>
          <StatusPill tone={status.tone}>{status.label}</StatusPill>
        </span>
      )}
      actions={server && admin && (
        <>
          <Button size="sm" disabled={busy} onClick={() => actions.test(server)} className={`transition-[background-color,scale] ${ease} active:scale-[0.97]`}>
            <RefreshCw size={14} aria-hidden className={busy ? 'animate-spin motion-reduce:animate-none' : ''} />
            {busy ? s.testing : s.test}
          </Button>
          <IconButton label={s.editLabel(server.name)} onClick={() => actions.edit(server)}><Pencil size={15} aria-hidden /></IconButton>
          <IconButton label={s.removeLabel(server.name)} onClick={() => actions.remove(server)} className="hover:text-bad"><Trash2 size={15} aria-hidden /></IconButton>
        </>
      )}
    >
      {server && (
        <>
          <dl className="m-0 grid grid-cols-[72px_minmax(0,1fr)] items-baseline gap-x-4 gap-y-2.5 px-5 py-4 text-[13px] leading-5">
            <Fact label={server.transport === 'http' ? s.address : s.command}>
              <span className="flex items-center gap-1">
                <code className="min-w-0 break-all font-mono text-xs text-code-fg">{addressOf(server) || s.dash}</code>
                {addressOf(server) && <CopyButton text={addressOf(server)} label={s.copyAddress} showText={false} />}
              </span>
            </Fact>
            <Fact label={s.credentials}>{server.has_credentials ? s.credentialsSaved : <span className="text-muted">{s.credentialsNone}</span>}</Fact>
            <Fact label={s.lastChecked}>
              <span className="tabular-nums">{server.last_checked_at ? formatTime(server.last_checked_at, timezone) : <span className="text-muted">{s.neverConnected}</span>}</span>
            </Fact>
            <Fact label={s.lastCalled}>
              <span className="tabular-nums">{server.last_called_at ? formatTime(server.last_called_at, timezone) : <span className="text-muted">{s.never}</span>}</span>
            </Fact>
          </dl>
          {((server.status === 'failed' && server.last_error) || testError) && (
            <p role="alert" className="mx-5 mb-4 break-words rounded-lg border border-bad-line bg-bad-soft px-3 py-2 text-xs leading-5 text-bad-text">
              {testError ? s.testFailed(testError) : server.last_error}
            </p>
          )}
          <div className="border-t border-line">
            <Tools key={server.id} server={server} admin={admin} />
          </div>
        </>
      )}
    </Drawer>
  );
}
