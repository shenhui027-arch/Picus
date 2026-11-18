import { ChevronRight, Pencil, RefreshCw, Trash2 } from 'lucide-react';
import { useEffect, useId, useRef, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { formatAgo, formatNumber, formatRecent } from '../../lib/format';
import { Badge, Button, ConfirmDialog, Drawer, EmptyState, IconButton, Switch, Table, TBody, Td, Th, THead, Tabs, TabsList, TabsTrigger, Tooltip, Tr } from '../../ui';
import { useTimezone } from '../incidents/time';
import { useServerTools, useUpdateTool, type McpServer, type McpTool, type ToolKind } from './api';
import { CopyButton, Expand, SearchBox, ServerStatus, SkeletonRows, WriteCount } from './parts';
import { addressOf, type ServerActions } from './server';
import { paramsOf, summaryOf } from './text';

/** The description as the tool wrote it, line breaks kept. */
function Description({ text }: { text: string }) {
  if (!text.trim()) return null;
  return <p className="m-0 max-w-[62ch] whitespace-pre-line text-[13px] leading-[22px] text-muted">{text.trim()}</p>;
}

function Params({ schema }: { schema: unknown }) {
  const { t } = useTranslation('mcp', { keyPrefix: 'tool.params' });
  const params = paramsOf(schema);
  if (params.length === 0) return null;
  return (
    <section className="flex flex-col gap-2">
      <h4 className="text-xs font-medium text-dim">{t('title')}</h4>
      <div className="overflow-x-auto rounded-lg border border-line">
        <Table className="text-xs">
          <THead className="bg-panel-2/50 text-dim">
            <Tr><Th>{t('name')}</Th><Th>{t('type')}</Th><Th><span className="sr-only">{t('required')}</span></Th><Th>{t('description')}</Th></Tr>
          </THead>
          <TBody>
            {params.map(param => (
              <Tr key={param.name} className="align-top">
                <Td className="whitespace-nowrap font-mono text-fg">{param.name}</Td>
                <Td className="font-mono text-dim">{param.type}</Td>
                <Td className="whitespace-nowrap">{param.required ? <span className="text-accent-text">{t('required')}</span> : <span className="text-dim">{t('optional')}</span>}</Td>
                <Td className="min-w-[200px] text-muted">{param.description}</Td>
              </Tr>
            ))}
          </TBody>
        </Table>
      </div>
    </section>
  );
}

/** The tool's read / write marking as two tabs. */
function KindPicker({ value, disabled, onPick }: { value: ToolKind; disabled: boolean; onPick: (kind: ToolKind) => void }) {
  const { t } = useTranslation('mcp', { keyPrefix: 'tool' });
  return (
    <Tabs value={value} onValueChange={kind => onPick(kind as ToolKind)}>
      <TabsList aria-label={t('marking')}>
        <TabsTrigger value="read" disabled={disabled}>{t('kind.read')}</TabsTrigger>
        <TabsTrigger value="write" disabled={disabled}>{t('kind.write')}</TabsTrigger>
      </TabsList>
    </Tabs>
  );
}

function ToolRow({ serverID, tool, expanded, onToggle }: { serverID: number; tool: McpTool; expanded: boolean; onToggle: () => void }) {
  const { t } = useTranslation('mcp', { keyPrefix: 'tool' });
  const timezone = useTimezone();
  const update = useUpdateTool(serverID, tool.id);
  const [confirming, setConfirming] = useState(false);
  const [confirmingWrite, setConfirmingWrite] = useState(false);
  const [confirmingRelabel, setConfirmingRelabel] = useState(false);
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
  // The server stopped calling this tool a write tool: enabling it lets the agent call it without approval.
  const nowRead = tool.reconfirm === 'kind' && tool.kind === 'read';
  const save = (input: { enabled: boolean; kind: ToolKind }, onSuccess?: () => void) => update.mutate({ ...input, seen_kind: tool.kind, seen_reconfirm: tool.reconfirm }, { onSuccess });

  function pick(kind: ToolKind) {
    update.reset();
    // Marking a write tool read-only lets the agent call it directly, so it needs a deliberate second step.
    if (kind === 'read') setConfirming(true);
    // A tool that becomes a write tool starts disabled (the server does the same), so it needs its own deliberate enabling.
    else save({ enabled: false, kind });
  }

  const enable = (
    <Switch
      checked={shown.enabled} aria-label={t('enable', { name: tool.name })}
      onCheckedChange={enabled => {
        if (update.isPending) return;
        update.reset();
        // Allowing a write tool decides about every later call, so it is asked about.
        if (enabled && write) setConfirmingWrite(true);
        else if (enabled && nowRead) setConfirmingRelabel(true);
        else save({ enabled, kind: tool.kind });
      }}
    />
  );

  return (
    <li ref={row} className={`motion-base border-t border-panel-2 transition-colors ${expanded ? 'bg-bg/40' : ''}`}>
      <div className={`motion-fast flex items-center gap-3 pr-5 transition-colors ${expanded ? '' : 'hover:bg-panel-2/40'}`}>
        <button
          type="button" aria-expanded={expanded} aria-controls={panelID} onClick={onToggle}
          className="flex min-w-0 flex-1 items-center gap-2.5 rounded-md py-2.5 pl-4 text-left focus-visible:-outline-offset-2"
        >
          <ChevronRight size={15} aria-hidden className={`motion-base shrink-0 text-dim transition-transform ${expanded ? 'rotate-90' : ''}`} />
          <span className="flex min-w-0 flex-1 flex-col">
            <span className={`truncate font-mono text-[13px] font-medium leading-5 ${write ? 'text-muted' : 'text-fg'}`}>{tool.name}</span>
            <span className={`motion-base text-xs leading-[18px] transition-colors ${expanded ? 'text-[13px] leading-5 text-fg' : 'truncate text-dim'}`}>{summaryOf(tool.description) || t('noDescription')}</span>
          </span>
        </button>
        {tool.reconfirm && !shown.enabled && <Badge tone="bad">{t(tool.reconfirm === 'server' ? 'reconfirm.server' : nowRead ? 'reconfirm.wasWrite' : 'reconfirm.nowWrite')}</Badge>}
        {write && <Badge tone="warn">{t('needsApproval')}</Badge>}
        <Badge tone={write ? 'warn' : 'neutral'}>{write ? t('kind.write') : t('kind.read')}</Badge>
        {enable}
      </div>
      <Expand open={expanded} id={panelID}>
        <div role="region" aria-label={t('details', { name: tool.name })} className="flex flex-col gap-4 pb-5 pl-[42px] pr-5 pt-1">
          <Description text={tool.description} />
          <Params schema={tool.schema} />
          <div className="flex flex-wrap items-center gap-x-3 gap-y-2 border-t border-panel-2 pt-3 text-xs text-dim">
            <span className="font-medium">{t('marking')}</span>
            <KindPicker value={shown.kind} disabled={update.isPending} onPick={pick} />
            <span>{t('sourceOf', { source: t(`source.${tool.kind_source}`) })}</span>
            {tool.last_called_at && (
              <Tooltip content={formatRecent(tool.last_called_at, timezone)}>
                <span tabIndex={0} className="ml-auto rounded-sm">{t('lastCall', { time: formatAgo(tool.last_called_at) })}</span>
              </Tooltip>
            )}
          </div>
          {update.isError && !confirmingWrite && !confirmingRelabel && !confirming && (
            <p role="alert" className="ui-reveal text-xs text-bad">{update.error.message}</p>
          )}
        </div>
      </Expand>
      <ConfirmDialog
        open={confirmingWrite} onOpenChange={next => { if (!next) { update.reset(); setConfirmingWrite(false); } }}
        tone="primary" title={t('confirmWrite.title', { name: tool.name })} confirm={t('confirmWrite.action')} pending={update.isPending}
        error={update.isError ? update.error.message : undefined}
        onConfirm={() => save({ enabled: true, kind: tool.kind }, () => setConfirmingWrite(false))}
      >
        {t('confirmWrite.text')}
      </ConfirmDialog>
      <ConfirmDialog
        open={confirmingRelabel} onOpenChange={next => { if (!next) { update.reset(); setConfirmingRelabel(false); } }}
        tone="primary" title={t('confirmRelabel.title', { name: tool.name })} confirm={t('confirmRelabel.action')} pending={update.isPending}
        error={update.isError ? update.error.message : undefined}
        onConfirm={() => save({ enabled: true, kind: 'read' }, () => setConfirmingRelabel(false))}
      >
        {t('confirmRelabel.text')}
      </ConfirmDialog>
      <ConfirmDialog
        open={confirming} onOpenChange={next => { if (!next) { update.reset(); setConfirming(false); } }}
        tone="primary" title={t('confirmRead.title', { name: tool.name })} confirm={t('confirmRead.action')} pending={update.isPending}
        error={update.isError ? update.error.message : undefined}
        onConfirm={() => save({ enabled: tool.enabled, kind: 'read' }, () => setConfirming(false))}
      >
        {t('confirmRead.text')}
      </ConfirmDialog>
    </li>
  );
}

function Tools({ server }: { server: McpServer }) {
  const { t } = useTranslation('mcp', { keyPrefix: 'tools' });
  const { t: tc } = useTranslation('mcp');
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
    <section aria-label={t('title')} className="flex flex-col">
      <div className="flex flex-wrap items-center gap-2 px-5 pb-2.5 pt-4">
        <h3 className="text-[13px] font-semibold">{t('title')}</h3>
        <span className="text-xs tabular-nums text-dim">
          {tools.data ? tc('toolsEnabled', { enabled: formatNumber(items.filter(tool => tool.enabled).length), count: formatNumber(tools.data.total) }) : formatNumber(server.tool_count)}
        </span>
        {writeCount > 0 && <WriteCount count={writeCount} />}
        {filterable && (
          <div className="ml-auto flex items-center gap-2">
            <SearchBox value={query} onChange={setQuery} label={t('searchLabel')} placeholder={t('searchPlaceholder')} className="w-[180px]" />
            <button
              type="button" aria-pressed={onlyWrite} onClick={() => setOnlyWrite(!onlyWrite)}
              className={`motion-fast h-8 rounded-lg border px-2.5 text-xs font-medium transition-[background-color,border-color,color]
                ${onlyWrite ? 'border-warn/40 bg-warn-soft text-warn' : 'border-line-strong text-muted hover:text-fg'}`}
            >
              {t('onlyWrite')}
            </button>
          </div>
        )}
      </div>
      {tools.isPending && <SkeletonRows rows={4} className="border-t border-panel-2" />}
      {tools.isError && <EmptyState tone="bad" title={t('failed')} action={<Button size="sm" onClick={() => void tools.refetch()}>{tc('retry')}</Button>}>{tools.error.message}</EmptyState>}
      {tools.data && items.length === 0 && <p className="border-t border-panel-2 px-5 py-4 text-[13px] text-muted">{t('emptyAdmin')}</p>}
      {items.length > 0 && shown.length === 0 && <p className="border-t border-panel-2 px-5 py-4 text-[13px] text-muted">{t('noMatch')}</p>}
      {shown.length > 0 && (
        <ul className="m-0 list-none border-b border-panel-2 p-0">
          {shown.map(tool => (
            <ToolRow
              key={tool.id} serverID={server.id} tool={tool} expanded={expanded === tool.id}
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
export function ServerDrawer({ open, server, actions, testError, onClose }: {
  open: boolean; server: McpServer | null; actions: ServerActions; testError: string; onClose: () => void;
}) {
  const { t } = useTranslation('mcp');
  const timezone = useTimezone();
  const busy = server ? actions.testing(server) : false;
  return (
    <Drawer
      open={open} onClose={onClose} width="w-[min(680px,100vw)]"
      title={server?.name}
      meta={server && (
        <span className="flex items-center gap-2">
          <Badge>{t(`transport.${server.transport}`)}</Badge>
          <ServerStatus server={server} />
        </span>
      )}
      actions={server && (
        <>
          <Button size="sm" disabled={busy} onClick={() => actions.test(server)}>
            <RefreshCw size={14} aria-hidden className={busy ? 'animate-spin' : ''} />
            {busy ? t('actions.testing') : t('actions.test')}
          </Button>
          <IconButton label={t('actions.editNamed', { name: server.name })} onClick={() => actions.edit(server)}><Pencil size={15} aria-hidden /></IconButton>
          <IconButton tone="danger" label={t('actions.removeNamed', { name: server.name })} onClick={() => actions.remove(server)}><Trash2 size={15} aria-hidden /></IconButton>
        </>
      )}
    >
      {server && (
        <>
          <dl className="m-0 grid grid-cols-[minmax(72px,max-content)_minmax(0,1fr)] items-baseline gap-x-4 gap-y-2.5 px-5 py-4 text-[13px] leading-5">
            <Fact label={server.transport === 'http' ? t('drawer.address') : t('drawer.command')}>
              <span className="flex items-center gap-1">
                <code className="min-w-0 break-all font-mono text-xs text-code-fg">{addressOf(server) || '—'}</code>
                {addressOf(server) && <CopyButton text={addressOf(server)} label={t('copy.address')} showText={false} />}
              </span>
            </Fact>
            <Fact label={t('drawer.credentials')}>{server.has_credentials ? t('drawer.credentialsSaved') : <span className="text-muted">{t('drawer.credentialsNone')}</span>}</Fact>
            <Fact label={t('drawer.lastChecked')}>
              <span className="tabular-nums">{server.last_checked_at ? formatRecent(server.last_checked_at, timezone) : <span className="text-muted">{t('drawer.neverConnected')}</span>}</span>
            </Fact>
            <Fact label={t('drawer.lastCalled')}>
              <span className="tabular-nums">{server.last_called_at ? formatRecent(server.last_called_at, timezone) : <span className="text-muted">{t('drawer.never')}</span>}</span>
            </Fact>
          </dl>
          {((server.status === 'failed' && server.last_error) || testError) && (
            <p role="alert" className="ui-reveal mx-5 mb-4 break-words rounded-lg border border-bad-line bg-bad-soft px-3 py-2 text-xs leading-5 text-bad-text">
              {testError ? t('actions.testFailed', { message: testError }) : server.last_error}
            </p>
          )}
          <div className="border-t border-line">
            <Tools key={server.id} server={server} />
          </div>
        </>
      )}
    </Drawer>
  );
}
