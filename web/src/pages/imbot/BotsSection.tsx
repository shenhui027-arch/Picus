import { Check, ChevronRight, Copy } from 'lucide-react';
import { useId, useState, type FormEvent, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { copyToClipboard } from '../../lib/clipboard';
import { languages } from '../../i18n';
import {
  Button, ConfirmDialog, EmptyState, IconButton, InfoTip, Input, Monogram, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, Spinner,
  StatusPill, Swap, Switch, toast, ToggleChips, WarningBanner, type Tone,
} from '../../ui';
import { usePlatforms, useSavePlatform, useTestPlatform, type BotMode, type BotState, type Platform, type PlatformId, type PlatformInput, type TestResult } from './api';

const stateTone: Record<BotState, Tone> = { disabled: 'neutral', connecting: 'info', connected: 'ok', listening: 'ok', error: 'bad' };
const dotColor: Record<BotState, string> = { disabled: 'bg-line-strong', connecting: 'bg-info', connected: 'bg-ok', listening: 'bg-ok', error: 'bg-bad' };

const officialUrl: Record<PlatformId, string> = {
  feishu: 'https://open.feishu.cn',
  dingtalk: 'https://api.dingtalk.com',
  wecom: 'https://qyapi.weixin.qq.com',
};

/** Settings → IM bots: one connection per chat platform, with its status and credentials. */
export function BotsSection() {
  const { t } = useTranslation('imbot');
  const platforms = usePlatforms();
  const [chosen, setChosen] = useState<PlatformId>('feishu');

  if (platforms.isPending) return <Skeleton />;
  if (platforms.isError) {
    return (
      <EmptyState tone="bad" title={t('failed')} action={<Button size="sm" onClick={() => void platforms.refetch()}>{t('retry')}</Button>}>
        {platforms.error.message}
      </EmptyState>
    );
  }
  const items = platforms.data.items;
  if (items.length === 0) return <EmptyState title={t('empty')} />;
  const selected = items.find(item => item.platform === chosen) ?? items[0];

  return (
    <div className="@container flex max-w-[1120px] flex-col gap-4">
      <div className="grid min-h-[480px] overflow-hidden rounded-[10px] border border-line bg-panel @2xl:grid-cols-[232px_minmax(0,1fr)]">
        <PlatformList items={items} selected={selected.platform} onSelect={setChosen} />
        <PlatformDetail key={selected.platform} platform={selected} />
      </div>
    </div>
  );
}

const ROW = 40;
const GAP = 2;

/** The three platforms; the selected row's background is one element that slides to the row, as in the model list. */
function PlatformList({ items, selected, onSelect }: { items: Platform[]; selected: PlatformId; onSelect: (platform: PlatformId) => void }) {
  const { t } = useTranslation('imbot');
  const index = items.findIndex(item => item.platform === selected);
  return (
    <nav aria-label={t('listLabel')} className="border-b border-line p-2 @2xl:border-b-0 @2xl:border-r">
      <ul className="relative flex flex-col" style={{ gap: GAP }}>
        {index >= 0 && (
          <span
            aria-hidden
            className="motion-base pointer-events-none absolute inset-x-0 top-0 rounded-lg bg-selected shadow-[inset_0_0_0_1px_var(--color-line-strong)] transition-transform"
            style={{ height: ROW, transform: `translateY(${index * (ROW + GAP)}px)` }}
          />
        )}
        {items.map(item => {
          const active = item.platform === selected;
          const state = item.status.state;
          return (
            <li key={item.platform}>
              <button
                type="button"
                aria-current={active ? 'true' : undefined}
                onClick={() => onSelect(item.platform)}
                style={{ height: ROW }}
                className={`motion-fast relative flex w-full items-center gap-2.5 rounded-lg px-2.5 text-left text-[13px] transition-colors ${active ? 'text-fg' : 'text-muted hover:bg-panel-2/60 hover:text-fg'}`}
              >
                <Monogram name={t(`platform.${item.platform}`)} muted={state === 'disabled'} />
                <span className={`min-w-0 flex-1 truncate ${active ? 'font-medium' : ''} ${state === 'disabled' ? 'text-dim' : ''}`}>{t(`platform.${item.platform}`)}</span>
                <span aria-hidden className={`motion-base size-2 shrink-0 rounded-full transition-colors ${dotColor[state]}`} />
                <span className="sr-only">{t(`state.${state}`)}</span>
              </button>
            </li>
          );
        })}
      </ul>
    </nav>
  );
}

const keys = ['enabled', 'mode', 'app_id', 'base_url', 'agent_id', 'robot_code', 'card_template_id', 'language'] as const;

function baselineOf(platform: Platform): PlatformInput {
  return {
    enabled: platform.enabled,
    mode: platform.mode,
    app_id: platform.app_id,
    base_url: platform.base_url,
    agent_id: platform.agent_id,
    robot_code: platform.robot_code,
    card_template_id: platform.card_template_id,
    language: platform.language || 'zh-CN',
    app_secret: '',
    verify_token: '',
    encrypt_key: '',
  };
}

const secretKeys = ['app_secret', 'verify_token', 'encrypt_key'] as const;

function PlatformDetail({ platform }: { platform: Platform }) {
  const { t } = useTranslation('imbot');
  const id = platform.platform;
  const save = useSavePlatform(id);
  const test = useTestPlatform(id);
  const [draft, setDraft] = useState<PlatformInput>(() => baselineOf(platform));
  const [advanced, setAdvanced] = useState(!!platform.base_url);
  const [result, setResult] = useState<TestResult | null>(null);
  const [confirming, setConfirming] = useState(false);

  const baseline = baselineOf(platform);
  // Someone else saved meanwhile (the list polls): an untouched form follows, one being edited keeps its edits.
  const [seen, setSeen] = useState(baseline);
  if (keys.some(key => seen[key] !== baseline[key])) {
    setSeen(baseline);
    if (!keys.some(key => draft[key] !== seen[key]) && !secretKeys.some(key => draft[key].trim() !== '')) setDraft(baseline);
  }
  const dirty = keys.some(key => draft[key] !== baseline[key]) || secretKeys.some(key => draft[key].trim() !== '');
  // The mode is chosen only where both exist; DingTalk has Stream alone, WeCom callbacks alone.
  const chooseMode = platform.supports_stream && platform.supports_callback;
  const mode: BotMode = chooseMode ? draft.mode : platform.supports_stream ? 'stream' : 'callback';
  const callbackMode = mode === 'callback';
  // A new address or app ID drops the stored secrets on the server, so they have to be typed again.
  const credentialsChanged = draft.base_url.trim() !== baseline.base_url || draft.app_id.trim() !== baseline.app_id;
  const needsToken = id === 'wecom' || (id === 'feishu' && callbackMode);
  // The secrets still to type again are marked, so a save held back by them says why.
  const missing = {
    app_secret: credentialsChanged && draft.app_secret.trim() === '',
    verify_token: credentialsChanged && needsToken && platform.has_verify_token && draft.verify_token.trim() === '',
    encrypt_key: credentialsChanged && needsToken && platform.has_encrypt_key && draft.encrypt_key.trim() === '',
  };
  const secretMissing = missing.app_secret || missing.verify_token || missing.encrypt_key;
  // Changing the app ID wipes this platform's bindings, which cannot be undone.
  const appChanged = baseline.app_id !== '' && draft.app_id.trim() !== baseline.app_id;
  const set = <K extends keyof PlatformInput>(key: K, value: PlatformInput[K]) => {
    setDraft(current => ({ ...current, [key]: value }));
    setResult(null);
  };
  const keeps = (has: boolean) => (credentialsChanged ? t('secretRetype') : has && platform.credentials_ok ? t('secretKept') : '');

  const submit = (event: FormEvent) => {
    event.preventDefault();
    if (!dirty || save.isPending || secretMissing) return;
    if (appChanged) setConfirming(true);
    else commit();
  };

  const commit = () => {
    setConfirming(false);
    const trimmed = Object.fromEntries(Object.entries(draft).map(([key, value]) => [key, typeof value === 'string' ? value.trim() : value])) as unknown as PlatformInput;
    save.mutate({ ...trimmed, mode }, {
      onSuccess: saved => { setDraft(baselineOf(saved)); toast({ title: t('saved'), tone: 'ok' }); },
      onError: error => toast({ title: error.message, tone: 'bad' }),
    });
  };

  const runTest = () => test.mutate(undefined, { onSuccess: setResult, onError: error => setResult({ ok: false, code: '', detail: error.message }) });
  const state = platform.status.state;

  return (
    <form onSubmit={submit} autoComplete="off" className="ui-swap flex min-w-0 flex-col">
      <div className="flex items-center gap-3 border-b border-panel-2 px-5 py-3.5">
        <Monogram name={t(`platform.${id}`)} size="lg" muted={!draft.enabled} />
        <div className="flex min-w-0 flex-1 items-center gap-2.5">
          <h3 className="truncate text-[15px] font-semibold">{t(`platform.${id}`)}</h3>
          <InfoTip>{t('scopeTip')}</InfoTip>
          <Swap token={`${state}`}><StatusPill tone={stateTone[state]}>{t(`state.${state}`)}</StatusPill></Swap>
        </div>
        <label className="flex shrink-0 items-center gap-2 text-[13px] text-muted">
          {t('enabled')}
          <Switch checked={draft.enabled} onCheckedChange={value => set('enabled', value)} />
        </label>
      </div>

      <div role="status" className="empty:hidden">
        {state === 'error' && (
          <Swap token={`${platform.status.code}|${platform.status.detail}`} className="block">
            <p className="border-b border-panel-2 px-5 py-2.5 text-[13px] leading-5 text-bad-text">
              {t(`reason.${platform.status.code}`, { defaultValue: platform.status.code })}
              {platform.status.detail && <span className="ml-2 break-words font-mono text-xs text-muted">{platform.status.detail}</span>}
            </p>
          </Swap>
        )}
      </div>

      {!platform.credentials_ok && (
        <div className="px-5 pt-4"><WarningBanner title={t('credentialsLost')} /></div>
      )}

      <div className="grid max-w-[720px] grid-cols-[128px_minmax(0,1fr)] items-center gap-x-4 gap-y-3 px-5 py-4 max-sm:grid-cols-1 max-sm:gap-y-1.5">
        {chooseMode && (
          <Row label={t('field.mode')} tip={id === 'feishu' ? t('streamOfficialTip') : undefined}>
            {fid => (
              <ToggleChips
                single
                aria-labelledby={`${fid}-l`}
                value={[mode]}
                onChange={([value]) => set('mode', value)}
                options={[
                  { value: 'stream', label: t('mode.stream') },
                  { value: 'callback', label: t('mode.callback') },
                ]}
              />
            )}
          </Row>
        )}

        <Row label={t(`field.${id}.app_id`)}>
          {fid => (
            <Input id={fid} value={draft.app_id} onChange={event => set('app_id', event.target.value)} maxLength={512} spellCheck={false} className="font-mono" />
          )}
        </Row>
        {id === 'wecom' && (
          <Row label={t('field.wecom.agent_id')}>
            {fid => (
              <Input id={fid} value={draft.agent_id} onChange={event => set('agent_id', event.target.value)} maxLength={512} spellCheck={false} className="font-mono" />
            )}
          </Row>
        )}
        <Row label={t(`field.${id}.app_secret`)}>
          {fid => (
            <Input id={fid}
              type="password" autoComplete="new-password" value={draft.app_secret} onChange={event => set('app_secret', event.target.value)} aria-invalid={missing.app_secret || undefined}
              placeholder={keeps(platform.has_app_secret)} maxLength={512} spellCheck={false} className="font-mono"
            />
          )}
        </Row>
        {id === 'dingtalk' && (
          <>
            <Row label={t('field.dingtalk.robot_code')}>
              {fid => (
                <Input id={fid} value={draft.robot_code} onChange={event => set('robot_code', event.target.value)} placeholder={t('robotCodePlaceholder')} maxLength={512} spellCheck={false} className="font-mono" />
              )}
            </Row>
            <Row label={t('field.dingtalk.card_template_id')} tip={t('cardTemplateTip')}>
              {fid => (
                <Input id={fid} value={draft.card_template_id} onChange={event => set('card_template_id', event.target.value)} maxLength={512} spellCheck={false} className="font-mono" />
              )}
            </Row>
          </>
        )}
        {(id === 'wecom' || (id === 'feishu' && callbackMode)) && (
          <Row label={t(`field.${id}.verify_token`)}>
            {fid => (
              <Input id={fid}
                type="password" autoComplete="new-password" value={draft.verify_token} onChange={event => set('verify_token', event.target.value)} aria-invalid={missing.verify_token || undefined}
                placeholder={keeps(platform.has_verify_token)} maxLength={512} spellCheck={false} className="font-mono"
              />
            )}
          </Row>
        )}
        {(id === 'wecom' || (id === 'feishu' && callbackMode)) && (
          <Row label={t(`field.${id}.encrypt_key`)}>
            {fid => (
              <Input id={fid}
                type="password" autoComplete="new-password" value={draft.encrypt_key} onChange={event => set('encrypt_key', event.target.value)} aria-invalid={missing.encrypt_key || undefined}
                placeholder={keeps(platform.has_encrypt_key)} maxLength={512} spellCheck={false} className="font-mono"
              />
            )}
          </Row>
        )}
        {callbackMode && (
          <Row label={t('field.callbackUrl')} tip={id === 'wecom' ? t('wecomTip') : undefined}>
            {fid => (
              <CallbackUrl id={fid} url={platform.callback_url} />
            )}
          </Row>
        )}
      </div>

      <div className="border-t border-panel-2 px-5 py-3">
        <button
          type="button"
          aria-expanded={advanced}
          onClick={() => setAdvanced(open => !open)}
          className="motion-fast -ml-1 inline-flex h-7 items-center gap-1 rounded-md px-1 text-[13px] text-muted transition-colors hover:text-fg"
        >
          <ChevronRight size={14} aria-hidden className={`motion-fast transition-transform ${advanced ? 'rotate-90' : ''}`} />
          {t('advanced')}
        </button>
        {advanced && (
          <div className="ui-reveal mt-3 grid max-w-[720px] grid-cols-[128px_minmax(0,1fr)] items-center gap-x-4 gap-y-3 max-sm:grid-cols-1 max-sm:gap-y-1.5">
            <Row label={t('field.base_url')} tip={t('baseUrlTip')}>
              {fid => (
                <Input id={fid} value={draft.base_url} onChange={event => set('base_url', event.target.value)} placeholder={officialUrl[id]} maxLength={512} spellCheck={false} className="font-mono" />
              )}
            </Row>
            <Row label={t('field.language')} tip={t('languageTip')}>
              {fid => (
                <Select value={draft.language} onValueChange={value => set('language', value)}>
                  <SelectTrigger id={fid} className="!w-[200px]"><SelectValue /></SelectTrigger>
                  <SelectContent>{languages.map(language => <SelectItem key={language.code} value={language.code}>{language.name}</SelectItem>)}</SelectContent>
                </Select>
              )}
            </Row>
          </div>
        )}
      </div>

      <div className="flex min-h-[58px] flex-wrap items-center gap-x-3 gap-y-2 border-t border-panel-2 px-5 py-3">
        <Button disabled={dirty || test.isPending} onClick={runTest}>
          {test.isPending && <Spinner />}
          {t('test')}
        </Button>
        <div role="status" className="min-w-0 flex-1 text-[13px] leading-5">
          {result && (
            <span key={`${result.ok}|${result.code}|${result.detail}`} className={`ui-reveal inline-flex flex-wrap items-center gap-x-2 ${result.ok ? 'text-ok' : 'text-bad-text'}`}>
              {result.ok ? <><Check size={14} aria-hidden />{t('testOk')}</> : t(`reason.${result.code}`, { defaultValue: result.code })}
              {!result.ok && result.detail && <span className="break-words font-mono text-xs text-muted">{result.detail}</span>}
            </span>
          )}
        </div>
        <Button type="submit" variant="primary" disabled={!dirty || save.isPending || secretMissing}>
          {save.isPending && <Spinner />}
          {t('save')}
        </Button>
      </div>

      <ConfirmDialog
        open={confirming}
        onOpenChange={setConfirming}
        title={t('appChangeTitle', { platform: t(`platform.${id}`) })}
        confirm={t('save')}
        pending={save.isPending}
        onConfirm={commit}
      >
        {t('appChangeBody')}
      </ConfirmDialog>
    </form>
  );
}

/** A label with its control; on a narrow screen they stack. `tip` is what is worth knowing about the field, on hover. */
function Row({ label, tip, children }: { label: string; tip?: string; children: (id: string) => ReactNode }) {
  const id = useId();
  return (
    <>
      <label id={`${id}-l`} htmlFor={id} className="flex items-center gap-0.5 text-[13px] text-muted">
        {label}
        {tip && <InfoTip>{tip}</InfoTip>}
      </label>
      <div className="flex min-w-0 items-center">{children(id)}</div>
    </>
  );
}

function CallbackUrl({ id, url }: { id: string; url: string }) {
  const { t } = useTranslation('imbot');
  const [copied, setCopied] = useState(false);
  const copy = async () => {
    if (!await copyToClipboard(url)) {
      toast({ title: t('copyFailed'), tone: 'bad' });
      return;
    }
    setCopied(true);
    setTimeout(() => setCopied(false), 1500);
  };
  return (
    <div className="flex min-w-0 flex-1 items-center gap-1.5">
      <Input id={id} readOnly value={url} placeholder="—" onFocus={event => event.target.select()} className="font-mono text-xs" />
      {url ? (
        <IconButton label={t('copy')} onClick={copy}>{copied ? <Check size={15} aria-hidden className="text-ok" /> : <Copy size={15} aria-hidden />}</IconButton>
      ) : (
        <InfoTip>{t('needsPublicUrl')}</InfoTip>
      )}
    </div>
  );
}

function Skeleton() {
  const { t } = useTranslation('imbot');
  return (
    <div role="status" aria-label={t('loading')} className="@container flex max-w-[1120px] flex-col gap-4">
      <div className="grid min-h-[480px] overflow-hidden rounded-[10px] border border-line bg-panel @2xl:grid-cols-[232px_minmax(0,1fr)]">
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
          <span className="ui-skeleton h-8 w-full rounded-lg" />
        </div>
      </div>
    </div>
  );
}
