import { ChevronRight, MoreHorizontal, Send, TriangleAlert } from 'lucide-react';
import { useState, type FormEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { formatNumber } from '../../lib/format';
import { parseTokens } from '../../lib/tokens';
import {
  Button, ConfirmDialog, Dialog, DialogContent, DialogFooter, DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger, Field, InfoTip, Input, Select, SelectContent, SelectGroup, SelectItem, SelectLabel,
  SelectSeparator, SelectTrigger, SelectValue, Spinner, Swap, toast,
} from '../../ui';
import {
  retrievalError, useEmbedding, useRerank, useSaveEmbedding, useSaveRerank, type Capability, type EmbeddingConfig, type EmbeddingInput, type Model, type Provider, type RerankConfig,
} from './api';
import { hostOf, InputLimit } from './parts';

type Kind = 'embedding' | 'rerank';
const NONE = 'none';
const modelNameKey = (name: string) => name.trim().replace(/:latest$/, '');

function parseDimensions(text: string): number | null {
  const value = text.trim();
  if (value === '') return 0;
  if (!/^\d+$/.test(value)) return null;
  const n = Number(value);
  return n >= 1 && n <= 4000 ? n : null;
}

function parseMaxInput(text: string): number | null {
  if (text.trim() === '') return 0;
  const n = parseTokens(text);
  return n !== null && n >= 1 && n <= 1_000_000 ? n : null;
}

/** The usable models of one kind with their providers, grouped for a picker; only OpenAI-compatible providers serve vectors and rerank. */
function usable(items: Provider[], capability: Capability) {
  return items
    .filter(provider => provider.enabled && provider.kind === 'openai')
    .map(provider => ({ provider, models: provider.models.filter(model => model.enabled && model.capability === capability) }))
    .filter(group => group.models.length > 0);
}

/**
 * The vector and rerank models next to the default models: one picker each, and under it where
 * the text goes. Choosing a model does not save it; the confirmation that names the host does.
 */
export function RetrievalBar({ items }: { items: Provider[] }) {
  return (
    <div className="flex flex-col divide-y divide-line rounded-[10px] border border-line bg-panel">
      <RetrievalRow kind="embedding" items={items} />
      <RetrievalRow kind="rerank" items={items} />
    </div>
  );
}

function RetrievalRow({ kind, items }: { kind: Kind; items: Provider[] }) {
  const { t } = useTranslation('llm');
  const embedding = useEmbedding();
  const rerank = useRerank();
  const query = kind === 'embedding' ? embedding : rerank;
  const config: EmbeddingConfig | RerankConfig | undefined = query.data;
  const saveEmbedding = useSaveEmbedding();
  const saveRerank = useSaveRerank();
  const [pending, setPending] = useState<number | null>(null);
  const [stopping, setStopping] = useState(false);
  const groups = usable(items, kind);
  const id = `retrieval-${kind}`;
  const configured = config?.model_id != null;

  const stop = () => {
    const done = { onSuccess: () => setStopping(false), onError: (error: Error) => toast({ title: retrievalError(t, error), tone: 'bad' }) };
    if (kind === 'embedding') saveEmbedding.mutate({ model_id: null, confirm_host: '', dimensions: 0, max_input_tokens: 0, query_prefix: '', document_prefix: '', batch_model_id: null, batch_confirm_host: '' }, done);
    else saveRerank.mutate({ model_id: null, confirm_host: '' }, done);
  };
  const choose = (value: string) => {
    if (value !== NONE) return setPending(Number(value));
    if (!configured) return;
    if (kind === 'embedding') setStopping(true);
    else stop();
  };

  return (
    <div className="flex min-h-[54px] flex-wrap items-center gap-x-6 gap-y-2 px-4 py-2.5">
      <span className="flex w-[104px] shrink-0 items-center gap-0.5 text-[13px] font-semibold">
        {t(`retrieval.${kind}`)}
        <InfoTip>{t(`retrieval.${kind}Tip`)}</InfoTip>
      </span>
      <Select value={configured ? String(config.model_id) : NONE} onValueChange={choose} disabled={query.isPending || query.isError || (groups.length === 0 && !configured)}>
        <SelectTrigger id={id} aria-label={t(`retrieval.${kind}`)} className="!w-[260px] [&>span]:min-w-0 [&>span]:truncate">
          <SelectValue>
            {configured ? (
              <span className="flex min-w-0 items-baseline gap-2">
                <span className="max-w-[65%] shrink-0 truncate font-mono">{config.model_name || config.model}</span>
                <span className="min-w-0 truncate text-xs text-dim">{config.provider}</span>
              </span>
            ) : (
              <span className="text-dim">{t('retrieval.none')}</span>
            )}
          </SelectValue>
        </SelectTrigger>
        <SelectContent>
          <SelectItem value={NONE} className="text-muted">{t('retrieval.none')}</SelectItem>
          {groups.map(({ provider, models }) => (
            <SelectGroup key={provider.id}>
              <SelectSeparator />
              <SelectLabel>{provider.name}</SelectLabel>
              {models.map(model => <SelectItem key={model.id} value={String(model.id)} className="font-mono">{model.name}</SelectItem>)}
            </SelectGroup>
          ))}
        </SelectContent>
      </Select>

      {config && configured && <HostLine kind={kind} config={config} onConfirm={() => setPending(config.model_id)} />}
      {!query.isPending && !query.isError && groups.length === 0 && !configured && <span className="text-[13px] text-dim">{t(`retrieval.${kind}Missing`)}</span>}
      {query.isError && (
        <span role="alert" className="flex items-center gap-2 text-[13px] text-bad">
          <span>{query.error.message}</span>
          <Button size="sm" onClick={() => void query.refetch()}>{t('retry')}</Button>
        </span>
      )}

      {config && configured && (
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <button type="button" aria-label={t('models.more')} className="motion-fast -mr-1 ml-auto grid size-7 shrink-0 place-items-center rounded-md text-dim transition-colors hover:bg-panel-2 hover:text-fg data-[state=open]:bg-panel-2 data-[state=open]:text-fg">
              <MoreHorizontal size={16} aria-hidden />
            </button>
          </DropdownMenuTrigger>
          <DropdownMenuContent>
            {kind === 'embedding' && <DropdownMenuItem disabled={!config.enabled} onSelect={() => setPending(config.model_id)}>{t('retrieval.settings')}</DropdownMenuItem>}
            <DropdownMenuItem tone="danger" onSelect={() => choose(NONE)}>{t(`retrieval.stop_${kind}`)}</DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      )}

      {pending !== null && <ConfirmSendDialog key={pending} kind={kind} modelId={pending} items={items} embedding={embedding.data} onClose={() => setPending(null)} />}
      <ConfirmDialog
        open={stopping}
        onOpenChange={open => !open && !saveEmbedding.isPending && setStopping(false)}
        title={t('retrieval.stopTitle')}
        confirm={t('retrieval.stop')}
        pending={saveEmbedding.isPending}
        onConfirm={stop}
      >
        {t('retrieval.stopBody')}
      </ConfirmDialog>
    </div>
  );
}

/** Where the text goes, always on screen once a model is set; a changed address turns it into a warning with the way to confirm. */
function HostLine({ kind, config, onConfirm }: { kind: Kind; config: EmbeddingConfig | RerankConfig; onConfirm: () => void }) {
  const { t } = useTranslation('llm');
  const batch = kind === 'embedding' && 'batch_model_id' in config && config.batch_model_id !== null ? (config as EmbeddingConfig) : null;
  const needs = config.needs_confirm || !!batch?.batch_needs_confirm;
  if (!config.enabled) return <span className="text-[13px] text-warn">{t('retrieval.modelDisabled')}</span>;
  return (
    <Swap token={needs ? 'warn' : 'ok'} className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1">
      {needs ? (
        <>
          <span role="alert" className="flex min-w-0 items-center gap-1.5 text-[13px] text-warn">
            <TriangleAlert size={14} aria-hidden className="shrink-0" />
            <span className="min-w-0 break-words">{t('retrieval.moved', { host: config.needs_confirm ? config.host : batch?.batch_host })}</span>
          </span>
          <Button size="sm" onClick={onConfirm}>{t('retrieval.confirm')}</Button>
        </>
      ) : (
        <>
          <span className="flex min-w-0 items-center gap-1.5 text-[13px] text-muted">
            <Send size={13} aria-hidden className="shrink-0 text-dim" />
            <span className="min-w-0 break-words">{t(`retrieval.sendsTo_${kind}`, { host: config.host })}</span>
          </span>
          {batch && <span className="text-xs text-dim">{t('retrieval.batchHost', { host: batch.batch_host })}</span>}
          {kind === 'embedding' && 'input_limit_source' in config && <InputLimit source={config.input_limit_source} tokens={config.max_input_tokens} />}
        </>
      )}
    </Swap>
  );
}

/** A model's address as the admin will have to confirm it; the provider's name when it has none. */
function hostFor(provider: Provider | undefined): string {
  return provider ? hostOf(provider.base_url) || provider.name : '';
}

function findModel(items: Provider[], id: number | null | undefined): { model: Model; provider: Provider } | undefined {
  for (const provider of items) {
    const model = provider.models.find(m => m.id === id);
    if (model) return { model, provider };
  }
  return undefined;
}

/**
 * The one confirmation before text leaves the platform: what is sent, and to which host (large).
 * The advanced options of a vector model sit folded below it.
 */
function ConfirmSendDialog({ kind, modelId, items, embedding, onClose }: { kind: Kind; modelId: number; items: Provider[]; embedding: EmbeddingConfig | undefined; onClose: () => void }) {
  const { t } = useTranslation('llm');
  const saveEmbedding = useSaveEmbedding();
  const saveRerank = useSaveRerank();
  const target = findModel(items, modelId);
  const same = kind === 'embedding' && embedding?.model_id === modelId ? embedding : undefined;
  const [dimensions, setDimensions] = useState(same?.dimensions ? String(same.dimensions) : '');
  const [maxInput, setMaxInput] = useState(same?.max_input_tokens ? String(same.max_input_tokens) : '');
  const [queryPrefix, setQueryPrefix] = useState(same?.query_prefix ?? '');
  const [documentPrefix, setDocumentPrefix] = useState(same?.document_prefix ?? '');
  const [batchId, setBatchId] = useState<number | null>(same?.batch_model_id ?? null);
  const initialBatch = findModel(items, same?.batch_model_id);
  const [advanced, setAdvanced] = useState(() => same?.batch_model_id != null && (!initialBatch || !initialBatch.model.enabled || !initialBatch.provider.enabled));
  const mutation = kind === 'embedding' ? saveEmbedding : saveRerank;

  if (!target) return null;
  const host = hostFor(target.provider);
  const targetKey = modelNameKey(target.model.model);
  const batchCandidates = items
    .filter(provider => provider.enabled && provider.kind === 'openai' && provider.id !== target.provider.id)
    .map(provider => ({
      provider,
      models: provider.models.filter(model => model.enabled && model.capability === 'embedding' && modelNameKey(model.model) === targetKey),
    }))
    .filter(group => group.models.length > 0);
  const batch = findModel(items, batchId);
  const batchHost = batch ? hostFor(batch.provider) : '';
  const parsedDimensions = parseDimensions(dimensions);
  const parsedMaxInput = parseMaxInput(maxInput);
  const numbersValid = parsedDimensions !== null && parsedMaxInput !== null;
  const busy = mutation.isPending;
  const hosts = [host, ...(batchHost ? [batchHost] : [])];

  const submit = (event: FormEvent) => {
    event.preventDefault();
    if (parsedDimensions === null || parsedMaxInput === null) return;
    const done = { onSuccess: onClose };
    if (kind === 'embedding') {
      const input: EmbeddingInput = {
        model_id: modelId,
        confirm_host: host,
        dimensions: parsedDimensions,
        max_input_tokens: parsedMaxInput,
        query_prefix: queryPrefix,
        document_prefix: documentPrefix,
        batch_model_id: batchId,
        batch_confirm_host: batchHost,
      };
      saveEmbedding.mutate(input, {
        onSuccess: data => {
          onClose();
          const n = data.input_limit_source === 'assumed' ? data.max_input_tokens : data.measured_input_tokens || data.max_input_tokens;
          if (data.input_limit_source === 'assumed') toast({ title: n ? t('retrieval.assumed', { n: formatNumber(n) }) : t('retrieval.assumedPlain'), tone: 'warn' });
          else if (data.input_limit_source === 'lower_bound' && n) toast({ title: t('retrieval.lowerBound', { n: formatNumber(n) }), tone: 'ok' });
          else if (data.measured_input_tokens) toast({ title: t('retrieval.measured', { n: formatNumber(data.measured_input_tokens) }), tone: 'ok' });
        },
      });
    } else {
      saveRerank.mutate({ model_id: modelId, confirm_host: host }, done);
    }
  };

  return (
    <Dialog open onOpenChange={open => !open && !busy && onClose()}>
      <DialogContent size="md" align="top" title={t(`retrieval.dialog.title_${kind}`)} onEscapeKeyDown={event => busy && event.preventDefault()} onInteractOutside={event => busy && event.preventDefault()}>
        <form onSubmit={submit} className="flex flex-col gap-3">
          <div className="flex flex-col gap-2.5 rounded-lg border border-line bg-bg px-3.5 py-3">
            {hosts.map((value, index) => (
              <div key={value + index} className="flex min-w-0 flex-col gap-0.5">
                {hosts.length > 1 && <span className="text-xs text-dim">{t(index === 0 ? 'retrieval.dialog.hostMain' : 'retrieval.dialog.hostBatch')}</span>}
                <span className="break-all font-mono text-lg font-semibold leading-7">{value}</span>
              </div>
            ))}
            <span className="min-w-0 truncate text-xs text-dim">{target.provider.name} · <span className="font-mono">{target.model.name}</span></span>
          </div>

          <div className="flex flex-col gap-1.5">
            <p className="text-[13px] font-medium">{t('retrieval.dialog.sent')}</p>
            <ul className="flex list-disc flex-col gap-1 pl-5 text-[13px] leading-5 text-muted marker:text-dim">
              {(kind === 'embedding' ? ['text', 'future', 'query'] : ['query', 'passages']).map(item => <li key={item}>{t(`retrieval.dialog.${kind}.${item}`)}</li>)}
            </ul>
            {kind === 'embedding' && embedding?.model_id != null && embedding.model_id !== modelId && embedding.host && (
              <p className="text-[13px] leading-5 text-warn">{t('retrieval.dialog.previous', { host: embedding.host })}</p>
            )}
          </div>

          {kind === 'embedding' && (
            <>
              <button
                type="button"
                aria-expanded={advanced}
                onClick={() => setAdvanced(!advanced)}
                className="motion-fast -mx-1 flex items-center gap-1.5 self-start rounded-md px-1 py-0.5 text-[13px] font-medium transition-colors hover:bg-panel-2"
              >
                <ChevronRight size={14} aria-hidden className={`motion-fast transition-transform ${advanced ? 'rotate-90' : ''}`} />
                {t('retrieval.advanced.title')}
              </button>
              {advanced && (
                <div className="ui-reveal grid gap-x-3 gap-y-3 sm:grid-cols-2">
                  <Field label={<span className="inline-flex items-center gap-1">{t('retrieval.advanced.dimensions')}<InfoTip>{t('retrieval.advanced.dimensionsTip')}</InfoTip></span>} error={parsedDimensions === null ? t('retrieval.advanced.dimensionsInvalid') : undefined}>
                    {control => <Input {...control} inputMode="numeric" value={dimensions} placeholder={t('retrieval.advanced.auto')} onChange={event => setDimensions(event.target.value)} className="font-mono tabular-nums" />}
                  </Field>
                  <Field label={<span className="inline-flex items-center gap-1">{t('retrieval.advanced.maxInput')}<InfoTip>{t('retrieval.advanced.maxInputTip')}</InfoTip></span>} error={parsedMaxInput === null ? t('retrieval.advanced.maxInputInvalid') : undefined}>
                    {control => <Input {...control} value={maxInput} placeholder={t('retrieval.advanced.auto')} onChange={event => setMaxInput(event.target.value)} spellCheck={false} className="font-mono tabular-nums" />}
                  </Field>
                  <Field label={<span className="inline-flex items-center gap-1">{t('retrieval.advanced.queryPrefix')}<InfoTip>{t('retrieval.advanced.prefixTip')}</InfoTip></span>}>
                    {control => <Input {...control} value={queryPrefix} spellCheck={false} maxLength={200} onChange={event => setQueryPrefix(event.target.value)} className="font-mono text-xs" />}
                  </Field>
                  <Field label={t('retrieval.advanced.documentPrefix')}>
                    {control => <Input {...control} value={documentPrefix} spellCheck={false} maxLength={200} onChange={event => setDocumentPrefix(event.target.value)} className="font-mono text-xs" />}
                  </Field>
                  <div className="sm:col-span-2">
                    <Field label={<span className="inline-flex items-center gap-1">{t('retrieval.advanced.batch')}<InfoTip>{t('retrieval.advanced.batchTip')}</InfoTip></span>}>
                      {control => (
                        <Select value={batchId === null ? NONE : String(batchId)} onValueChange={value => setBatchId(value === NONE ? null : Number(value))} disabled={batchCandidates.length === 0 && batchId === null}>
                          <SelectTrigger {...control}><SelectValue>{batch ? <span className="truncate font-mono">{batch.provider.name} · {hostFor(batch.provider)}</span> : <span className="text-dim">{t('retrieval.advanced.batchNone')}</span>}</SelectValue></SelectTrigger>
                          <SelectContent>
                            <SelectItem value={NONE} className="text-muted">{t('retrieval.advanced.batchNone')}</SelectItem>
                            {batchCandidates.map(({ provider, models }) => models.map(model => <SelectItem key={model.id} value={String(model.id)}>{provider.name} · {hostFor(provider)}</SelectItem>))}
                          </SelectContent>
                        </Select>
                      )}
                    </Field>
                  </div>
                </div>
              )}
            </>
          )}

          {mutation.isError && <p role="alert" className="ui-reveal text-[13px] leading-5 text-bad-text">{retrievalError(t, mutation.error)}</p>}

          <DialogFooter>
            <Button onClick={onClose} disabled={busy}>{t('add.cancel')}</Button>
            <Button type="submit" variant="primary" disabled={busy || !numbersValid}>
              {busy && <Spinner />}
              {t('retrieval.dialog.confirm')}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
