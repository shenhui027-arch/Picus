import { AlertCircle, Check, Gauge } from 'lucide-react';
import { useEffect, useState, type FormEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { formatTokens, fullTokens } from '../../lib/tokens';
import { Button, Dialog, DialogContent, DialogFooter, Field, Input, Monogram, SearchBox, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, Spinner, toast, Tooltip, useKept } from '../../ui';
import { discoverError, prefixCheckOf, priceCurrencies, useAddModels, useCreateProvider, useDiscover, usePresets, useUpdateModel, type Capability, type Discovered, type Model, type Preset, type PriceCurrency } from './api';
import { AdvancedFields, CapabilitySelect, ModelSpecFields, specFrom, specValues, type ModelSpec } from './parts';

/**
 * Adding a provider: pick a service, adjust what it filled in, add. The dialog then turns into the
 * model picker for the new provider, so the next step needs no extra click.
 */
export function AddProviderDialog({ open, onOpenChange, onCreated }: { open: boolean; onOpenChange: (open: boolean) => void; onCreated: (id: number) => void }) {
  const { t } = useTranslation('llm');
  const [created, setCreated] = useState<number | null>(null);
  const [wasOpen, setWasOpen] = useState(open);
  if (open !== wasOpen) {
    setWasOpen(open);
    if (open && created !== null) setCreated(null);
  }
  useEffect(() => {
    if (open || created === null) return;
    const timer = setTimeout(() => setCreated(null), 200);
    return () => clearTimeout(timer);
  }, [open, created]);
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent size="lg" title={created === null ? t('add.title') : t('discover.title')}>
        {created === null ? (
          <AddProviderForm onCancel={() => onOpenChange(false)} onCreated={id => { setCreated(id); onCreated(id); }} />
        ) : (
          <div key={created} className="ui-swap flex flex-col gap-3">
            <DiscoverPicker providerId={created} cancelLabel={t('discover.later')} onDone={() => onOpenChange(false)} />
          </div>
        )}
      </DialogContent>
    </Dialog>
  );
}

function AddProviderForm({ onCancel, onCreated }: { onCancel: () => void; onCreated: (id: number) => void }) {
  const { t } = useTranslation('llm');
  const presets = usePresets();
  const create = useCreateProvider();
  const [preset, setPreset] = useState<Preset | null>(null);
  const [name, setName] = useState('');
  const [baseUrl, setBaseUrl] = useState('');
  const [apiKey, setApiKey] = useState('');
  const [showKey, setShowKey] = useState(false);
  const presetName = (p: Preset) => t(`presets.${p.key}`, { defaultValue: p.name });

  const choose = (p: Preset) => {
    setPreset(p);
    setName(presetName(p));
    setBaseUrl(p.base_url);
    setApiKey('');
    setShowKey(p.needs_key);
    create.reset();
  };
  const submit = (event: FormEvent) => {
    event.preventDefault();
    if (!preset) return;
    create.mutate(
      { kind: preset.kind, name, base_url: baseUrl, api_key: showKey ? apiKey.trim() : '', enabled: true },
      { onSuccess: provider => onCreated(provider.id) },
    );
  };

  return (
    <form onSubmit={submit} autoComplete="off" className="flex flex-col gap-4">
      <div role="radiogroup" aria-label={t('add.preset')} className="grid grid-cols-2 gap-2 sm:grid-cols-4">
        {presets.isPending
          ? Array.from({ length: 7 }, (_, i) => <span key={i} className="ui-skeleton h-10 rounded-lg" />)
          : presets.data?.map((p, i, all) => {
              const selected = preset?.key === p.key;
              return (
                <Tooltip key={p.key} content={presetName(p)}>
                  <label
                    className={`motion-fast flex min-h-11 min-w-0 cursor-pointer items-center has-[:focus-visible]:outline-2 has-[:focus-visible]:outline-offset-2 has-[:focus-visible]:outline-accent-fg ${i === all.length - 1 && all.length % 4 === 3 ? 'col-span-2' : ''} gap-2 rounded-lg border px-2.5 text-left text-[13px] transition-[background-color,border-color,transform] active:scale-[0.98] ${selected ? 'border-accent-fg bg-accent-soft text-fg' : 'border-line-strong bg-bg text-muted hover:border-dim hover:text-fg'}`}
                  >
                    <input type="radio" className="sr-only" name="provider-preset" value={p.key} checked={selected} onChange={() => choose(p)} />
                    <Monogram name={presetName(p)} size="sm" />
                    <span className="truncate">{presetName(p)}</span>
                  </label>
                </Tooltip>
              );
            })}
      </div>

      {preset && (
        <div key={preset.key} className="ui-reveal flex flex-col gap-3">
          <Field label={t('add.name')}>{control => <Input {...control} value={name} onChange={e => setName(e.target.value)} required maxLength={100} />}</Field>
          <Field label={t('add.baseUrl')}>
            {control => (
              <Input
                {...control}
                value={baseUrl}
                onChange={e => setBaseUrl(e.target.value)}
                required={preset.kind === 'openai'}
                placeholder={preset.kind === 'anthropic' ? 'https://api.anthropic.com' : 'http://host:port/v1'}
                spellCheck={false}
                className="font-mono"
              />
            )}
          </Field>
          {showKey ? (
            <Field label={t('add.apiKey')}>
              {control => <Input {...control} type="password" autoComplete="off" value={apiKey} onChange={e => setApiKey(e.target.value)} spellCheck={false} className="font-mono" />}
            </Field>
          ) : (
            <button type="button" onClick={() => setShowKey(true)} className="motion-fast self-start text-[13px] text-accent-fg transition-colors hover:text-accent-text">
              + {t('add.addKey')}
            </button>
          )}
        </div>
      )}

      {create.isError && <p role="alert" className="ui-reveal text-[13px] text-bad">{create.error.message}</p>}

      <DialogFooter>
        <Button onClick={onCancel}>{t('add.cancel')}</Button>
        <Button type="submit" variant="primary" disabled={!preset || create.isPending}>
          {create.isPending && <Spinner />}
          {t('add.submit')}
        </Button>
      </DialogFooter>
    </form>
  );
}

export function DiscoverDialog({ providerId, open, onOpenChange }: { providerId: number; open: boolean; onOpenChange: (open: boolean) => void }) {
  const { t } = useTranslation('llm');
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent size="lg" title={t('discover.title')}>
        <DiscoverPicker providerId={providerId} cancelLabel={t('discover.cancel')} onDone={() => onOpenChange(false)} />
      </DialogContent>
    </Dialog>
  );
}

/** The provider's model list to tick: already added ones are ticked and greyed, the rest are added together. */
function DiscoverPicker({ providerId, cancelLabel, onDone }: { providerId: number; cancelLabel: string; onDone: () => void }) {
  const { t } = useTranslation('llm');
  const discover = useDiscover(providerId, true);
  const add = useAddModels();
  const [search, setSearch] = useState('');
  const [chosen, setChosen] = useState<Set<string>>(new Set());
  const [picked, setPicked] = useState<Record<string, Capability>>({});
  // What the admin set of each chosen chat model; until then, what the service or the table says.
  const [specs, setSpecs] = useState<Record<string, ModelSpec>>({});
  const specOf = (item: Discovered) => specs[item.model] ?? specFrom(item);
  const capabilityOf = (item: Discovered) => picked[item.model] ?? item.suggested_capability ?? 'chat';

  const items = discover.data?.items ?? [];
  const needle = search.trim().toLowerCase();
  const shown = items.filter(item => item.model.toLowerCase().includes(needle));
  const selectable = shown.filter(item => !item.known);
  const allChosen = selectable.length > 0 && selectable.every(item => chosen.has(item.model));

  const toggle = (model: string) => setChosen(current => {
    const next = new Set(current);
    if (!next.delete(model)) next.add(model);
    return next;
  });
  const toggleAll = () => setChosen(current => {
    const next = new Set(current);
    for (const item of selectable) if (allChosen) next.delete(item.model); else next.add(item.model);
    return next;
  });
  const chosenItems = items.filter(item => chosen.has(item.model));
  const invalid = chosenItems.some(item => capabilityOf(item) === 'chat' && specValues(specOf(item)) === null);
  const submit = () => {
    if (invalid) return;
    const models = chosenItems.map(item => {
      const values = specValues(specOf(item));
      return capabilityOf(item) === 'chat' && values
        ? { model: item.model, ...values, capability: 'chat' as const }
        : { model: item.model, capability: capabilityOf(item) };
    });
    add.mutate({ providerId, models }, {
      onSuccess: result => {
        toast({ title: t('models.added', { count: result.items.length }), tone: 'ok' });
        onDone();
      },
    });
  };

  return (
    <>
      <div className="flex items-center gap-2">
        <SearchBox value={search} onChange={setSearch} label={t('discover.search')} placeholder={t('discover.search')} className="min-w-0 flex-1" />
        <Button size="sm" variant="ghost" onClick={toggleAll} disabled={selectable.length === 0}>
          {allChosen ? t('discover.clearAll') : t('discover.selectAll')}
        </Button>
      </div>

      <div className="-mx-1 h-[320px] overflow-y-auto rounded-lg border border-line bg-bg p-1">
        {discover.isPending ? (
          <div role="status" aria-label={t('discover.loading')} className="flex flex-col gap-1 p-1">
            {[62, 48, 70, 40, 56, 66, 44].map((w, i) => (
              <div key={i} className="flex h-8 items-center gap-2.5 px-1.5">
                <span className="ui-skeleton size-4 rounded" />
                <span className="ui-skeleton h-3 rounded" style={{ width: `${w}%` }} />
              </div>
            ))}
          </div>
        ) : discover.isError ? (
          <div role="alert" className="ui-reveal flex h-full flex-col items-center justify-center gap-3 px-6 text-center">
            <p className="flex items-start gap-2 text-[13px] leading-5 text-bad-text">
              <AlertCircle size={15} aria-hidden className="mt-0.5 shrink-0 text-bad" />
              <span className="break-words">{discoverError(t, discover.error)}</span>
            </p>
            <Button size="sm" onClick={() => void discover.refetch()} disabled={discover.isFetching}>
              {discover.isFetching && <Spinner />}
              {t('discover.retry')}
            </Button>
          </div>
        ) : shown.length === 0 ? (
          <p className="grid h-full place-items-center text-[13px] text-muted">{items.length === 0 ? t('discover.empty') : t('discover.noMatch')}</p>
        ) : (
          <ul className="ui-swap flex flex-col">
            {shown.map(item => {
              const checked = item.known || chosen.has(item.model);
              const chat = capabilityOf(item) === 'chat';
              const editing = !item.known && chosen.has(item.model) && chat;
              return (
                <li key={item.model} className={`flex flex-col rounded-md ${editing ? 'bg-panel-2/50' : ''}`}>
                  <div className="flex items-center gap-1.5">
                  <button
                    type="button"
                    role="checkbox"
                    aria-checked={checked}
                    disabled={item.known}
                    onClick={() => toggle(item.model)}
                    className="motion-fast group flex h-8 min-w-0 flex-1 items-center gap-2.5 rounded-md px-1.5 text-left transition-colors hover:bg-panel-2 disabled:hover:bg-transparent"
                  >
                    <span className={`motion-fast grid size-4 shrink-0 place-items-center rounded border transition-colors ${checked ? 'border-accent bg-accent text-on-accent' : 'border-line-strong group-hover:border-dim'} ${item.known ? 'opacity-40' : ''}`}>
                      {checked && <Check size={12} strokeWidth={3} aria-hidden />}
                    </span>
                    <span className={`min-w-0 flex-1 truncate font-mono text-[13px] ${item.known ? 'text-dim' : 'text-fg'}`}>{item.model}</span>
                    {!editing && chat && !item.known && !item.described ? (
                      <span className="shrink-0 text-xs text-warn">{t('discover.unknown')}</span>
                    ) : !editing && (
                      <>
                        {item.reasoning && <Gauge size={13} aria-label={t('models.reasoning')} className="shrink-0 text-dim" />}
                        {item.context_window > 0 && (
                          <Tooltip content={fullTokens(item.context_window)}>
                            <span className="shrink-0 text-xs tabular-nums text-dim">{formatTokens(item.context_window)}</span>
                          </Tooltip>
                        )}
                      </>
                    )}
                    {item.known && <span className="shrink-0 text-xs text-dim">{t('discover.added')}</span>}
                  </button>
                  {!item.known && (
                    <CapabilitySelect
                      value={capabilityOf(item)}
                      onChange={value => setPicked(current => ({ ...current, [item.model]: value }))}
                      label={t('capability.label')}
                      className="!h-7 !w-[84px] border-transparent bg-transparent"
                    />
                  )}
                  </div>
                  {editing && (
                    <div className="ui-reveal pb-2 pl-8 pr-2 pt-0.5">
                      <ModelSpecFields
                        compact
                        unknown={!item.described}
                        spec={specOf(item)}
                        onChange={spec => setSpecs(current => ({ ...current, [item.model]: spec }))}
                      />
                    </div>
                  )}
                </li>
              );
            })}
          </ul>
        )}
      </div>

      {add.isError && <p role="alert" className="ui-reveal text-[13px] text-bad">{add.error.message}</p>}

      <DialogFooter>
        <span className="mr-auto self-center text-xs text-dim">{chosen.size > 0 && t('discover.selected', { count: chosen.size })}</span>
        <Button onClick={onDone}>{cancelLabel}</Button>
        <Button variant="primary" disabled={chosen.size === 0 || invalid || add.isPending} onClick={submit}>
          {add.isPending && <Spinner />}
          {chosen.size > 0 ? t('discover.confirm', { count: chosen.size }) : t('models.add')}
        </Button>
      </DialogFooter>
    </>
  );
}

/** Display name, context window and reasoning: the details of a model that are not worth a column. */
export function EditModelDialog({ model, onOpenChange }: { model: Model | null; onOpenChange: (open: boolean) => void }) {
  const { t } = useTranslation('llm');
  const shown = useKept(model);
  return (
    <Dialog open={model !== null} onOpenChange={onOpenChange}>
      <DialogContent size="sm" title={t('edit.title')} description={shown && <span className="break-all font-mono">{shown.model}</span>}>
        {shown && <EditModelForm key={shown.id} model={shown} onDone={() => onOpenChange(false)} />}
      </DialogContent>
    </Dialog>
  );
}

function formatPriceInput(value: number | null | undefined): string {
  return value === null || value === undefined ? '' : String(value);
}

function parsePriceInput(raw: string): { ok: true; value: number | null } | { ok: false } {
  const trimmed = raw.trim();
  if (trimmed === '') return { ok: true, value: null };
  const n = Number(trimmed);
  if (!Number.isFinite(n) || n < 0 || n > 999_999.999999) return { ok: false };
  return { ok: true, value: n };
}

function hasAnyModelPricing(model: Model): boolean {
  return (
    model.input_price_per_m != null ||
    model.output_price_per_m != null ||
    model.cache_read_price_per_m != null ||
    model.cache_write_price_per_m != null ||
    model.price_currency != null
  );
}

function EditModelForm({ model, onDone }: { model: Model; onDone: () => void }) {
  const { t } = useTranslation('llm');
  const update = useUpdateModel();
  const [name, setName] = useState(model.name);
  const [spec, setSpec] = useState(() => specFrom(model));
  const [prefix, setPrefix] = useState(() => prefixCheckOf(model));
  const [currency, setCurrency] = useState<PriceCurrency | ''>(model.price_currency ?? '');
  const [inPrice, setInPrice] = useState(() => formatPriceInput(model.input_price_per_m));
  const [outPrice, setOutPrice] = useState(() => formatPriceInput(model.output_price_per_m));
  const [cacheReadPrice, setCacheReadPrice] = useState(() => formatPriceInput(model.cache_read_price_per_m));
  const [cacheWritePrice, setCacheWritePrice] = useState(() => formatPriceInput(model.cache_write_price_per_m));
  const values = specValues(spec);

  const parsedIn = parsePriceInput(inPrice);
  const parsedOut = parsePriceInput(outPrice);
  const parsedCacheRead = parsePriceInput(cacheReadPrice);
  const parsedCacheWrite = parsePriceInput(cacheWritePrice);
  const priceNumberInvalid = !parsedIn.ok || !parsedOut.ok || !parsedCacheRead.ok || !parsedCacheWrite.ok;
  const hasAnyPriceValue =
    (parsedIn.ok && parsedIn.value !== null) ||
    (parsedOut.ok && parsedOut.value !== null) ||
    (parsedCacheRead.ok && parsedCacheRead.value !== null) ||
    (parsedCacheWrite.ok && parsedCacheWrite.value !== null);
  const missingCurrency = hasAnyPriceValue && currency === '';
  const pricingInvalid = priceNumberInvalid || missingCurrency;

  const submit = (event: FormEvent) => {
    event.preventDefault();
    if (model.capability === 'chat' && values === null) return;
    if (pricingInvalid || !parsedIn.ok || !parsedOut.ok || !parsedCacheRead.ok || !parsedCacheWrite.ok) return;
    const pricingPatch = {
      input_price_per_m: parsedIn.value,
      output_price_per_m: parsedOut.value,
      cache_read_price_per_m: parsedCacheRead.value,
      cache_write_price_per_m: parsedCacheWrite.value,
      price_currency: currency === '' ? null : currency,
    };
    const changed = prefix !== prefixCheckOf(model) ? { prefix_check: prefix } : {};
    update.mutate(
      model.capability === 'chat' && values
        ? { id: model.id, name, ...values, ...changed, ...pricingPatch }
        : { id: model.id, name, ...pricingPatch },
      { onSuccess: onDone },
    );
  };

  return (
    <form onSubmit={submit} className="flex flex-col gap-3">
      <Field label={t('edit.name')}>{control => <Input {...control} autoFocus value={name} onChange={e => setName(e.target.value)} required maxLength={100} />}</Field>
      {/* Nothing known of it yet: say what to fill in, as when adding. */}
      {model.capability === 'chat' && <ModelSpecFields spec={spec} onChange={setSpec} unknown={model.context_window === 0 && model.max_output === 0} />}
      {model.capability === 'chat' && <AdvancedFields prefix={prefix} catalogValue={model.catalog_prefix_check} onChange={setPrefix} open={prefixCheckOf(model) !== 'catalog'} />}
      <details open={hasAnyModelPricing(model) || undefined} className="rounded-lg border border-line px-3 py-2 text-[13px]">
        <summary className="cursor-pointer select-none text-muted">{t('edit.pricing.title')}</summary>
        <div className="ui-reveal mt-3 flex flex-col gap-2.5">
          <div className="flex items-center gap-2">
            <span className="text-[13px] font-medium">{t('edit.pricing.currency')}</span>
            <Select value={currency || '__none__'} onValueChange={next => setCurrency(next === '__none__' ? '' : (next as PriceCurrency))}>
              <SelectTrigger aria-label={t('edit.pricing.currency')} className="ml-auto !w-auto min-w-[120px]">
                <SelectValue>{currency ? t(`edit.pricing.currencies.${currency}`) : t('edit.pricing.currencyNone')}</SelectValue>
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="__none__">{t('edit.pricing.currencyNone')}</SelectItem>
                {priceCurrencies.map(c => <SelectItem key={c} value={c}>{t(`edit.pricing.currencies.${c}`)}</SelectItem>)}
              </SelectContent>
            </Select>
          </div>
          <div className="grid grid-cols-2 gap-2">
            <Field label={t('edit.pricing.input')}>
              {control => (
                <Input {...control} type="number" step="any" min="0" inputMode="decimal" placeholder="—" value={inPrice} onChange={e => setInPrice(e.target.value)} className="font-mono tabular-nums" />
              )}
            </Field>
            <Field label={t('edit.pricing.output')}>
              {control => (
                <Input {...control} type="number" step="any" min="0" inputMode="decimal" placeholder="—" value={outPrice} onChange={e => setOutPrice(e.target.value)} className="font-mono tabular-nums" />
              )}
            </Field>
            <Field label={t('edit.pricing.cacheRead')}>
              {control => (
                <Input {...control} type="number" step="any" min="0" inputMode="decimal" placeholder="—" value={cacheReadPrice} onChange={e => setCacheReadPrice(e.target.value)} className="font-mono tabular-nums" />
              )}
            </Field>
            <Field label={t('edit.pricing.cacheWrite')}>
              {control => (
                <Input {...control} type="number" step="any" min="0" inputMode="decimal" placeholder="—" value={cacheWritePrice} onChange={e => setCacheWritePrice(e.target.value)} className="font-mono tabular-nums" />
              )}
            </Field>
          </div>
          <p className="m-0 text-xs leading-4 text-dim">{t('edit.pricing.hint')}</p>
          {missingCurrency && <p role="alert" className="m-0 text-xs leading-4 text-bad">{t('edit.pricing.currencyRequired')}</p>}
          {priceNumberInvalid && <p role="alert" className="m-0 text-xs leading-4 text-bad">{t('edit.pricing.invalid')}</p>}
        </div>
      </details>
      {update.isError && <p role="alert" className="ui-reveal text-[13px] text-bad">{update.error.message}</p>}
      <DialogFooter>
        <Button onClick={onDone}>{t('edit.cancel')}</Button>
        <Button type="submit" variant="primary" disabled={update.isPending || pricingInvalid || (model.capability === 'chat' && values === null)}>
          {update.isPending && <Spinner />}
          {t('edit.save')}
        </Button>
      </DialogFooter>
    </form>
  );
}
