import { applyNodeChanges, ReactFlowProvider, type NodeChange } from '@xyflow/react';
import { Check, ChevronDown, Eye, RotateCcw, X } from 'lucide-react';
import { useCallback, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useTimezone } from '../../lib/session';
import { Ago, Button, IconButton, Popover, PopoverContent, PopoverTrigger, Spinner, useKept } from '../../ui';
import { useVersions, type Catalog, type Definition, type Version } from './api';
import { Canvas } from './Canvas';
import { RefsContext, useRefGroups } from './fields';
import { Inspector } from './Inspector';
import { toFlow, type WfNode } from './model';

/** The version badge in the header; it opens the list of saved versions. */
export function VersionMenu({ workflowID, current, viewing, onView }: { workflowID: number; current: number; viewing: number | null; onView: (version: number) => void }) {
  const { t } = useTranslation('workflows');
  const timezone = useTimezone();
  const [open, setOpen] = useState(false);
  const versions = useVersions(workflowID, open);
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <button
          type="button" aria-label={t('versions.label')}
          className="motion-fast inline-flex h-6 items-center gap-0.5 rounded bg-panel-2 pl-1.5 pr-1 text-xs font-semibold text-muted transition-colors hover:bg-line-strong hover:text-fg data-[state=open]:bg-line-strong data-[state=open]:text-fg"
        >
          v{viewing ?? current}<ChevronDown size={12} aria-hidden />
        </button>
      </PopoverTrigger>
      <PopoverContent className="w-64 p-1">
        {versions.isPending && <p className="m-0 flex items-center gap-2 px-2.5 py-2 text-[13px] text-muted"><Spinner />{t('loading')}</p>}
        {versions.isError && <p role="alert" className="m-0 px-2.5 py-2 text-[13px] text-bad">{versions.error.message}</p>}
        <ul className="m-0 flex max-h-72 list-none flex-col overflow-y-auto p-0">
          {versions.data?.items.map(item => {
            const shown = (viewing ?? current) === item.version;
            return (
              <li key={item.version}>
                <button
                  type="button" aria-current={shown || undefined}
                  onClick={() => { setOpen(false); onView(item.version); }}
                  className={`motion-fast flex h-9 w-full items-center gap-2.5 rounded-md px-2.5 text-left text-[13px] transition-colors focus-visible:-outline-offset-2 ${shown ? 'bg-selected text-accent-text' : 'hover:bg-panel-2'}`}
                >
                  <span className="w-8 shrink-0 font-semibold tabular-nums">v{item.version}</span>
                  <span className="min-w-0 flex-1 truncate text-muted">{item.created_by}</span>
                  <Ago at={item.created_at} timezone={timezone} className="shrink-0 whitespace-nowrap text-xs tabular-nums text-dim" />
                  <span className="grid w-3.5 shrink-0 place-items-center">
                    {item.version === current ? <Check size={13} aria-label={t('versions.current')} className="text-accent-fg" /> : null}
                  </span>
                </button>
              </li>
            );
          })}
        </ul>
      </PopoverContent>
    </Popover>
  );
}

/** One saved version, read-only: its graph and, for a picked card, its settings; it can be loaded into the draft. */
export function VersionView({ version, definition, catalog, restorable, onRestore, onClose }: {
  version: Version;
  definition: Definition;
  catalog: Catalog | undefined;
  /** Whether it may be loaded into the draft: someone who edits, and not the version the draft already is. */
  restorable: boolean;
  onRestore: () => void;
  onClose: () => void;
}) {
  const { t } = useTranslation('workflows');
  const timezone = useTimezone();
  const [flowState] = useState(() => toFlow(definition));
  const [nodes, setNodes] = useState<WfNode[]>(flowState.nodes);
  const onNodesChange = useCallback((changes: NodeChange<WfNode>[]) => setNodes(list => applyNodeChanges(changes, list)), []);
  const picked = nodes.filter(node => node.selected);
  const open = picked.length === 1 ? picked[0] : null;
  const kept = useKept(open);
  const refs = useRefGroups(definition.trigger, definition.steps, definition.edges, kept?.id ?? null);
  const close = () => setNodes(list => list.map(node => (node.selected ? { ...node, selected: false } : node)));
  const noop = () => undefined;
  return (
    <ReactFlowProvider>
      <Canvas mode="view" nodes={nodes} edges={flowState.edges} catalog={catalog} onNodesChange={onNodesChange} focusId={open?.id} panelOpen={!!open}>
        <div className="ui-reveal absolute left-1/2 top-3 z-10 flex max-w-[calc(100%-1.5rem)] -translate-x-1/2 flex-wrap items-center justify-center gap-2 rounded-lg border border-line-strong bg-panel py-1 pl-3 pr-1 text-[13px] shadow-xl shadow-black/40">
          <Eye size={14} aria-hidden className="shrink-0 text-dim" />
          <span className="font-semibold tabular-nums">v{version.version}</span>
          <span className="text-muted">{version.created_by}</span>
          <Ago at={version.created_at} timezone={timezone} className="whitespace-nowrap text-xs tabular-nums text-dim" />
          {restorable && <Button size="sm" className="ml-1" onClick={onRestore}><RotateCcw size={13} aria-hidden />{t('versions.restore')}</Button>}
          <IconButton label={t('versions.back')} onClick={onClose}><X size={15} aria-hidden /></IconButton>
        </div>
      </Canvas>
      <aside
        data-open={!!open} inert={!open}
        onKeyDown={event => { if (event.key === 'Escape') close(); }}
        className="wf-panel absolute bottom-3 right-3 top-3 z-20 flex w-[min(380px,calc(100%-24px))] flex-col overflow-hidden rounded-xl border border-line-strong bg-panel shadow-2xl shadow-black/50"
      >
        {kept && (
          <RefsContext.Provider value={refs}>
            <Inspector
              node={nodes.find(node => node.id === kept.id) ?? kept} catalog={catalog} issues={[]} readOnly
              steps={definition.steps} edges={definition.edges}
              limitsValue={{ max_concurrent: definition.max_concurrent, dedupe_minutes: definition.dedupe_minutes }}
              onLimits={noop} onStep={noop} onTrigger={noop} onDelete={noop} onClose={close}
            />
          </RefsContext.Provider>
        )}
      </aside>
    </ReactFlowProvider>
  );
}
