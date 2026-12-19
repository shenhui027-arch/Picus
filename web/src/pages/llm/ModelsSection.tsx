import { Lock, Plus } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useSearchParams } from 'react-router';
import { useMe } from '../../lib/session';
import {
  Badge, Button, EmptyState, InfoTip, Monogram, Panel, Select, SelectContent, SelectGroup, SelectItem, SelectLabel, SelectSeparator, SelectTrigger, SelectValue, SkeletonRows, StatusDot, toast, Tooltip, useArrivals, type Tone,
} from '../../ui';
import { useChatModels, useProviders, useSetDefaults, type Defaults, type Provider, type Purpose } from './api';
import { AddProviderDialog } from './dialogs';
import { ProviderDetail } from './ProviderDetail';
import { RetrievalBar } from './RetrievalBar';
import { UsagePanel } from './UsagePanel';
import { statusOf, type ProviderStatus } from './parts';

const providerDotTone: Record<ProviderStatus, Tone> = {
  ok: 'ok',
  failed: 'bad',
  untested: 'neutral',
  disabled: 'neutral',
};

/** Settings → Models. Admins configure providers and their models; everybody else sees what can be used. */
export function ModelsSection() {
  const me = useMe();
  if (me.isPending) return <Skeleton />;
  if (!me.data) return null;
  return me.data.role === 'admin' ? <ProvidersView /> : <ReadOnlyView />;
}

function ProvidersView() {
  const { t } = useTranslation('llm');
  const providers = useProviders();
  const [params, setParams] = useSearchParams();
  const [adding, setAdding] = useState(false);

  if (providers.isPending) return <Skeleton />;
  if (providers.isError && !providers.data) {
    return (
      <div className="max-w-[1120px]">
        <Panel>
          <EmptyState compact tone="bad" title={t('failed')} action={<Button size="sm" onClick={() => void providers.refetch()}>{t('retry')}</Button>}>
            {providers.error.message}
          </EmptyState>
        </Panel>
      </div>
    );
  }

  const { items, defaults } = providers.data!;
  const wanted = Number(params.get('provider'));
  const selected = items.find(p => p.id === wanted) ?? items[0];
  const select = (id: number | undefined) => setParams(id ? { provider: String(id) } : {}, { replace: true });
  const selectedIndex = selected ? items.findIndex(p => p.id === selected.id) : -1;
  const nextAfterDelete = selectedIndex >= 0 ? (items[selectedIndex + 1] ?? items[selectedIndex - 1])?.id : undefined;

  return (
    <div className="@container flex max-w-[1120px] flex-col gap-4">
      <div className="flex flex-col divide-y divide-line rounded-[var(--radius-panel)] border border-line bg-panel">
        <DefaultsBar items={items} defaults={defaults} />
        <RetrievalBar items={items} />
      </div>
      {selected ? (
        <div className="grid overflow-hidden rounded-[var(--radius-panel)] border border-line bg-panel @2xl:max-h-[max(480px,68dvh)] @2xl:grid-cols-[232px_minmax(0,1fr)]">
          <ProviderList items={items} selectedId={selected.id} onSelect={select} onAdd={() => setAdding(true)} />
          <ProviderDetail key={selected.id} provider={selected} defaults={defaults} onDeleted={() => select(nextAfterDelete)} />
        </div>
      ) : (
        <Panel>
          <EmptyState
            title={t('providers.empty')}
            action={<Button variant="primary" onClick={() => setAdding(true)}><Plus size={15} aria-hidden />{t('providers.add')}</Button>}
          />
        </Panel>
      )}
      <UsagePanel isAdmin />
      <AddProviderDialog open={adding} onOpenChange={setAdding} onCreated={select} />
    </div>
  );
}

const ROW = 40;
const GAP = 2;

/**
 * The providers, one row each. The selected row's background is one element that slides to the
 * row (a transform), so moving the selection reads as one motion rather than two flashes.
 */
function ProviderList({ items, selectedId, onSelect, onAdd }: { items: Provider[]; selectedId?: number; onSelect: (id: number) => void; onAdd: () => void }) {
  const { t } = useTranslation('llm');
  const index = items.findIndex(p => p.id === selectedId);
  const isNew = useArrivals(items.map(p => p.id));
  const scroller = useRef<HTMLDivElement>(null);
  // A selection made elsewhere (a new provider, a link) is brought into view when the list scrolls.
  useEffect(() => {
    scroller.current?.querySelector('[aria-current="true"]')?.scrollIntoView({ block: 'nearest' });
  }, [selectedId]);
  return (
    <nav aria-label={t('providers.label')} className="flex min-h-0 min-w-0 flex-col border-b border-line @2xl:border-b-0 @2xl:border-r">
      <div ref={scroller} className="min-h-0 overflow-y-auto overscroll-contain p-2 @max-2xl:max-h-[220px]">
        <ul className="relative flex flex-col" style={{ gap: GAP }}>
          {index >= 0 && (
            <span
              aria-hidden
              className="motion-base pointer-events-none absolute inset-x-0 top-0 rounded-lg bg-accent-soft transition-transform"
              style={{ height: ROW, transform: `translateY(${index * (ROW + GAP)}px)` }}
            />
          )}
          {items.map(provider => {
            const status = statusOf(provider);
            const active = provider.id === selectedId;
            return (
              <li key={provider.id} className={isNew(provider.id) ? 'ui-reveal' : ''}>
                <button
                  type="button"
                  aria-current={active ? 'true' : undefined}
                  onClick={() => onSelect(provider.id)}
                  style={{ height: ROW }}
                  className={`motion-fast relative flex w-full items-center gap-2.5 rounded-lg px-2.5 text-left text-[13px] transition-colors ${active ? 'font-semibold text-accent-text' : 'text-muted hover:bg-panel-2/60 hover:text-fg'}`}
                >
                  <Monogram name={provider.name} muted={!provider.enabled} />
                  <span className={`min-w-0 flex-1 truncate ${active || provider.enabled ? '' : 'text-dim'}`}>{provider.name}</span>
                  <Tooltip content={t(`status.${status}`)} side="right">
                    <span className="-m-1.5 grid size-5 place-items-center">
                      <StatusDot tone={providerDotTone[status]} className={status === 'untested' ? 'border border-dim !bg-transparent' : undefined} />
                    </span>
                  </Tooltip>
                  <span className="sr-only">{t(`status.${status}`)}</span>
                </button>
              </li>
            );
          })}
        </ul>
      </div>
      <div className="border-t border-line p-2">
        <button
          type="button"
          onClick={onAdd}
          className="motion-fast flex h-9 w-full items-center gap-2 rounded-lg px-2.5 text-[13px] text-muted transition-colors hover:bg-panel-2/60 hover:text-fg"
        >
          <span className="grid size-6 place-items-center rounded-md border border-dashed border-line-strong"><Plus size={13} aria-hidden /></span>
          {t('providers.add')}
        </button>
      </div>
    </nav>
  );
}

/** The two defaults on one line; with nothing usable yet, a short note. */
function DefaultsBar({ items, defaults }: { items: Provider[]; defaults: Defaults }) {
  const { t } = useTranslation('llm');
  const groups = items
    .filter(p => p.enabled)
    .map(p => ({ provider: p, models: p.models.filter(m => m.enabled && m.capability === 'chat') }))
    .filter(g => g.models.length > 0);
  return (
    <div className="flex flex-wrap items-center gap-x-6 gap-y-2 px-4 py-2">
      <span className="flex items-center gap-0.5 text-[13px] font-semibold">
        {t('defaults.label')}
        <InfoTip>{t('defaults.tip')}</InfoTip>
      </span>
      {groups.length === 0 ? (
        <span className="text-[13px] text-muted">{t('defaults.noModels')}</span>
      ) : (
        <>
          <DefaultPicker purpose="chat" groups={groups} defaults={defaults} />
          <DefaultPicker purpose="investigation" groups={groups} defaults={defaults} />
        </>
      )}
    </div>
  );
}

const NONE = 'none';

function DefaultPicker({ purpose, groups, defaults }: { purpose: Purpose; groups: { provider: Provider; models: Provider['models'] }[]; defaults: Defaults }) {
  const { t } = useTranslation('llm');
  const setDefaults = useSetDefaults();
  const current = defaults[purpose];
  const id = `default-${purpose}`;
  // The closed control names the provider too: two providers can serve models of the same name.
  const chosen = groups.flatMap(g => g.models.map(m => ({ model: m, provider: g.provider }))).find(c => c.model.id === current);
  return (
    <span className="flex min-w-0 basis-full items-center gap-2.5 sm:basis-auto">
      <label htmlFor={id} className="shrink-0 text-[13px] text-muted">{t(`defaults.${purpose}`)}</label>
      <Select
        value={current === null ? NONE : String(current)}
        onValueChange={value =>
          setDefaults.mutate({ ...defaults, [purpose]: value === NONE ? null : Number(value) }, { onError: error => toast({ title: error.message, tone: 'bad' }) })
        }
      >
        <SelectTrigger id={id} className="w-full sm:w-[260px] [&>span]:min-w-0 [&>span]:truncate">
          <SelectValue>
            {chosen ? (
              <span className="flex min-w-0 items-baseline gap-2">
                <span className="max-w-[65%] shrink-0 truncate font-mono">{chosen.model.name}</span>
                <span className="min-w-0 truncate text-xs text-dim">{chosen.provider.name}</span>
              </span>
            ) : (
              <span className="text-dim">{t('defaults.none')}</span>
            )}
          </SelectValue>
        </SelectTrigger>
        <SelectContent>
          <SelectItem value={NONE} className="text-muted">{t('defaults.none')}</SelectItem>
          {groups.map(({ provider, models }) => (
            <SelectGroup key={provider.id}>
              <SelectSeparator />
              <SelectLabel>{provider.name}</SelectLabel>
              {models.map(m => <SelectItem key={m.id} value={String(m.id)} className="font-mono">{m.name}</SelectItem>)}
            </SelectGroup>
          ))}
        </SelectContent>
      </Select>
    </span>
  );
}

function Skeleton() {
  return (
    <div role="status" className="@container flex max-w-[1120px] flex-col gap-4">
      <div className="flex flex-col divide-y divide-line rounded-[var(--radius-panel)] border border-line bg-panel">
        {[0, 1, 2].map(i => (
          <div key={i} className="flex flex-wrap items-center gap-x-6 gap-y-2 px-4 py-2">
            <span className="ui-skeleton h-3.5 w-20 rounded" />
            <span className="ui-skeleton h-8 w-[260px] max-w-full rounded-lg" />
          </div>
        ))}
      </div>
      <div className="grid overflow-hidden rounded-[var(--radius-panel)] border border-line bg-panel @2xl:grid-cols-[232px_minmax(0,1fr)]">
        <div className="flex flex-col gap-0.5 border-b border-line p-2 @2xl:border-b-0 @2xl:border-r">
          {[70, 55, 80].map((w, i) => (
            <div key={i} className="flex h-10 items-center gap-2.5 px-2.5">
              <span className="ui-skeleton size-6 rounded-md" />
              <span className="ui-skeleton h-3 rounded" style={{ width: `${w}%` }} />
            </div>
          ))}
        </div>
        <div className="flex flex-col gap-5 p-5">
          <div className="flex items-center gap-3"><span className="ui-skeleton size-9 rounded-lg" /><span className="ui-skeleton h-4 w-40 rounded" /></div>
          <span className="ui-skeleton h-8 w-full rounded-lg" />
          <span className="ui-skeleton h-8 w-2/3 rounded-lg" />
          <span className="ui-skeleton mt-4 h-24 w-full rounded-lg" />
        </div>
      </div>
      <div className="flex h-11 items-center gap-6 rounded-[var(--radius-panel)] border border-line bg-panel px-[var(--panel-gutter)]">
        <span className="ui-skeleton h-3.5 w-24 rounded" />
        <span className="ui-skeleton h-3.5 w-48 rounded" />
      </div>
    </div>
  );
}

/** For everyone but admins: the models they can pick, and who can change them. */
function ReadOnlyView() {
  const { t } = useTranslation('llm');
  const models = useChatModels();
  const items = models.data?.items ?? [];
  const defaults = models.data?.defaults;
  return (
    <div className="flex max-w-[720px] flex-col gap-4">
      <Panel
        title={t('viewer.title')}
        actions={<span className="flex items-center gap-1.5 text-xs font-normal text-dim"><Lock size={13} aria-hidden />{t('viewer.adminOnly')}</span>}
      >
        {models.isPending ? (
          <SkeletonRows rows={3} />
        ) : models.isError && !models.data ? (
          <EmptyState compact tone="bad" title={t('failed')} action={<Button size="sm" onClick={() => void models.refetch()}>{t('retry')}</Button>}>{models.error.message}</EmptyState>
        ) : items.length === 0 ? (
          <EmptyState compact title={t('viewer.empty')} />
        ) : (
          <ul className="page-enter flex flex-col">
            {items.map(model => (
              <li key={model.id} className="flex h-11 items-center gap-3 border-b border-panel-2 px-4 last:border-b-0">
                <Monogram name={model.provider} size="sm" />
                <span className="min-w-0 truncate font-mono text-[13px]">{model.name}</span>
                <span className="min-w-0 flex-1 truncate text-xs text-dim">{model.provider}</span>
                {defaults?.chat === model.id && <Badge tone="accent">{t('models.defaultChat')}</Badge>}
                {defaults?.investigation === model.id && <Badge tone="accent">{t('models.defaultInvestigation')}</Badge>}
              </li>
            ))}
          </ul>
        )}
      </Panel>
      <UsagePanel isAdmin={false} />
    </div>
  );
}
