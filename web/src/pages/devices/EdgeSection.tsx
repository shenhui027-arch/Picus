import { ChevronRight } from 'lucide-react';
import { useId, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { copyToClipboard } from '../../lib/clipboard';
import { Link } from 'react-router';
import { useMe, useSystemInfo } from '../../lib/session';
import { Badge, Button, EmptyState, Expand, InfoTip, Input, Panel, Switch, Tabs, TabsContent, TabsList, TabsTrigger, toast, WarningBanner } from '../../ui';
import { useCreateEnrollmentToken, useDevices } from './api';
import { Consequence } from './blocks';
import { formatAt } from './format';
import { EnrollmentTokens } from './EnrollmentTokens';
import { KubernetesInstall } from './KubernetesInstall';

/** What the machine's owner lets the platform do there; all off unless set here, but for skill tools, which are on by default. Each change from the default becomes an install flag. */
interface Grants {
  actions: boolean; units: string; cleanDirs: string; certTargets: string;
  terminal: boolean; terminalUser: string; terminalRoot: boolean; upload: boolean; download: boolean;
  containers: boolean; socket: string;
  skillTools: boolean; skillScripts: boolean;
}

const defaultGrants: Grants = {
  actions: false, units: '', cleanDirs: '', certTargets: '',
  terminal: false, terminalUser: '', terminalRoot: false, upload: false, download: false,
  containers: false, socket: '',
  skillTools: true, skillScripts: false,
};

/** The items of a comma-separated list, trimmed; a space inside an item stays part of it. */
const items = (text: string) => text.split(/[,，]/).map(item => item.trim()).filter(Boolean);
/** The comma-separated value the flag takes. */
const asList = (text: string) => items(text).join(',');
type ListKey = 'units' | 'cleanDirs' | 'certTargets';
// Canonical absolute paths only: not /, and no //, /./, /../, or a trailing /, /. or /..
const canonicalPath = (value: string) => /^\/[A-Za-z0-9._/@+-]+$/.test(value) && !/\/\/|\/\.\.?\/|\/(\.\.?)?$/.test(value);

/**
 * What normalize_list in server/internal/devices/install.sh refuses, rule for rule, so a command is
 * not refused on the machine after being copied. install.sh is the authority: change them together.
 */
const listProblem: Record<ListKey, (item: string) => 'Format' | 'Forbidden' | null> = {
  units: item => {
    if (!/^[A-Za-z0-9][A-Za-z0-9@_.:-]*\*?$/.test(item)) return 'Format';
    const base = item.toLowerCase().replace(/\*$/, '');
    return /^(systemd-|dbus|getty@|picus-edge)/.test(base) || ['emergency', 'emergency.service', 'rescue', 'rescue.service'].includes(base) ? 'Forbidden' : null;
  },
  cleanDirs: item => (canonicalPath(item) ? null : 'Format'),
  certTargets: item => (/^[\][A-Za-z0-9._:-]+:[0-9]+$/.test(item) ? null : 'Format'),
};
/** The first item of a list that install.sh would refuse, and why. */
function badItem(key: ListKey, text: string) {
  for (const item of items(text)) {
    const problem = listProblem[key](item);
    if (problem) return { item, problem };
  }
  return null;
}

function terminalUserProblem(grants: Grants): 'terminalUserReserved' | 'terminalUserFormat' | 'terminalUserRoot' | null {
  const user = grants.terminalUser.trim();
  if (!user) return null;
  if (user === 'picus-edge') return 'terminalUserReserved';
  if (!/^[A-Za-z_][A-Za-z0-9_.-]*$/.test(user)) return 'terminalUserFormat';
  if (user === 'root') return 'terminalUserRoot';
  return null;
}

function socketProblem(socket: string): 'socketFormat' | null {
  const value = socket.trim();
  return value && !canonicalPath(value) ? 'socketFormat' : null;
}

/** A value safe to paste into sh: plain characters as they are, anything else single-quoted. */
const shellWord = (value: string) => (/^[\w@%+=:,./*-]+$/.test(value) && !value.includes('*') ? value : `'${value.replaceAll("'", `'\\''`)}'`);

/** The flags of install.sh (docs/部署.md §14); userPlaceholder stands in for a terminal user not typed yet. */
function grantFlags(grants: Grants, userPlaceholder: string): string {
  const flags: string[] = [];
  if (grants.actions) {
    flags.push('--allow-actions');
    if (asList(grants.units)) flags.push(`--action-units ${shellWord(asList(grants.units))}`);
    if (asList(grants.cleanDirs)) flags.push(`--action-clean-dirs ${shellWord(asList(grants.cleanDirs))}`);
  }
  if (asList(grants.certTargets)) flags.push(`--inspect-cert-targets ${shellWord(asList(grants.certTargets))}`);
  if (grants.terminal) {
    const user = grants.terminalUser.trim();
    flags.push(`--allow-terminal --terminal-user ${user ? shellWord(user) : userPlaceholder}`);
    if (grants.terminalRoot) flags.push('--terminal-allow-root');
    if (grants.upload) flags.push('--terminal-allow-upload');
    if (grants.download) flags.push('--terminal-allow-download');
  }
  if (grants.containers) {
    flags.push('--collect-containers');
    if (grants.socket.trim()) flags.push(`--container-socket ${shellWord(grants.socket.trim())}`);
  }
  if (!grants.skillTools) flags.push('--no-skill-tools');
  else if (grants.skillScripts) flags.push('--allow-skill-scripts');
  return flags.length ? ` ${flags.join(' ')}` : '';
}

/** One switch and its label; `hint` goes behind an info mark. */
function Toggle({ checked, onChange, label, hint, disabled }: { checked: boolean; onChange: (checked: boolean) => void; label: string; hint?: string; disabled?: boolean }) {
  const id = useId();
  return (
    <div className="flex items-center gap-2 text-[13px]">
      <Switch id={id} checked={checked} disabled={disabled} onCheckedChange={onChange} />
      <label htmlFor={id} className="font-medium">{label}</label>
      {hint && <InfoTip>{hint}</InfoTip>}
    </div>
  );
}

/** The optional grants, folded away: by default an Edge only reads. */
function GrantOptions({ grants, onChange, disabled }: { grants: Grants; onChange: (grants: Grants) => void; disabled?: boolean }) {
  const { t } = useTranslation('devices', { keyPrefix: 'edge.grants' });
  const [open, setOpen] = useState(false);
  const panelID = useId();
  const set = (patch: Partial<Grants>) => onChange({ ...grants, ...patch });
  const field = (key: 'units' | 'cleanDirs' | 'certTargets' | 'terminalUser' | 'socket', placeholder: string, invalid = false, error?: string) => (
    <label className="flex flex-col gap-1 text-[13px]">
      <span className="inline-flex items-center gap-1 font-medium">{t(key)}<InfoTip>{t(`${key}Hint`)}</InfoTip></span>
      <Input disabled={disabled} value={grants[key]} onChange={event => set({ [key]: event.target.value })} placeholder={placeholder} aria-invalid={invalid || !!error} spellCheck={false} className="font-mono" />
      {error && <span role="alert" className="ui-reveal text-xs text-bad">{error}</span>}
    </label>
  );
  const list = (key: ListKey, placeholder: string) => {
    const bad = badItem(key, grants[key]);
    return field(key, placeholder, false, bad ? t(`${key}${bad.problem}`, { item: bad.item }) : undefined);
  };
  const on = (['actions', 'terminal', 'containers', 'skillScripts'] as const).filter(key => grants[key]);
  const hasCertTargets = asList(grants.certTargets) !== '';
  const userErr = terminalUserProblem(grants);
  const sockErr = socketProblem(grants.socket);
  const group = 'flex flex-col gap-3 border-t border-line px-3 py-3 first:border-t-0';
  const grid = 'ui-reveal grid grid-cols-[repeat(auto-fit,minmax(200px,1fr))] gap-3';
  return (
    <div className="flex flex-col">
      <div className="flex flex-wrap items-center gap-2">
        <button
          type="button" aria-expanded={open} aria-controls={panelID} onClick={() => setOpen(!open)}
          className="motion-fast inline-flex w-fit items-center gap-1 rounded-md text-[13px] font-medium text-muted transition-colors hover:text-fg"
        >
          <ChevronRight size={14} aria-hidden className={`motion-base transition-transform ${open ? 'rotate-90' : ''}`} />
          {t('toggle')}
        </button>
        {!open && on.map(key => <span key={key} className="ui-reveal"><Badge tone={key === 'actions' ? 'accent' : 'warn'}>{t(`${key}Short`)}</Badge></span>)}
        {!open && !grants.skillTools && <span className="ui-reveal"><Badge tone="neutral">{t('skillToolsOffShort')}</Badge></span>}
        {!open && hasCertTargets && <span className="ui-reveal"><Badge tone="info">{t('certTargetsShort')}</Badge></span>}
      </div>
      <Expand open={open} id={panelID}>
        <div className="mt-2 flex flex-col rounded-lg border border-line">
          <div className={group}>
            <Toggle checked={grants.actions} disabled={disabled} onChange={actions => set({ actions })} label={t('actions')} hint={t('actionsHint')} />
            {grants.actions && (
              <div className={grid}>
                {list('units', 'nginx.service,app-*')}
                {list('cleanDirs', '/var/log/app')}
              </div>
            )}
          </div>
          <div className={group}>
            <Toggle checked={grants.terminal} disabled={disabled} onChange={terminal => set({ terminal })} label={t('terminal')} />
            {grants.terminal && (
              <>
                <Consequence>{t('terminalConsequence')}</Consequence>
                <div className={`${grid} items-start`}>
                  {field('terminalUser', 'ops', !grants.terminalUser.trim(), userErr ? t(userErr) : undefined)}
                  <div className="flex flex-wrap items-center gap-x-4 gap-y-2 pt-7">
                    <Toggle checked={grants.upload} disabled={disabled} onChange={upload => set({ upload })} label={t('upload')} />
                    <Toggle checked={grants.download} disabled={disabled} onChange={download => set({ download })} label={t('download')} />
                    <Toggle checked={grants.terminalRoot} disabled={disabled} onChange={terminalRoot => set({ terminalRoot })} label={t('terminalRoot')} hint={t('terminalRootHint')} />
                  </div>
                </div>
              </>
            )}
          </div>
          <div className={group}>
            <Toggle checked={grants.containers} disabled={disabled} onChange={containers => set({ containers })} label={t('containers')} />
            {grants.containers && (
              <>
                <Consequence>{t('containersConsequence')}</Consequence>
                <div className={grid}>{field('socket', t('socketPlaceholder'), false, sockErr ? t(sockErr) : undefined)}</div>
              </>
            )}
          </div>
          <div className={group}>
            <div className="flex flex-wrap items-center gap-x-6 gap-y-2">
              <Toggle
                checked={grants.skillTools}
                disabled={disabled}
                onChange={skillTools => set(skillTools ? { skillTools: true } : { skillTools: false, skillScripts: false })}
                label={t('skillTools')}
                hint={t('skillToolsHint')}
              />
              <Toggle
                checked={grants.skillTools && grants.skillScripts}
                disabled={disabled || !grants.skillTools}
                onChange={skillScripts => set({ skillScripts })}
                label={t('skillScripts')}
                hint={t('skillScriptsHint')}
              />
            </div>
            {grants.skillTools && grants.skillScripts && <Consequence>{t('skillScriptsConsequence')}</Consequence>}
          </div>
          <div className={group}>
            <div className="grid grid-cols-[repeat(auto-fit,minmax(200px,1fr))] gap-3">
              {list('certTargets', 'example.com:443')}
            </div>
          </div>
        </div>
      </Expand>
    </div>
  );
}

/**
 * localhost, 127.0.0.0/8 (also IPv4-mapped, which URL writes as [::ffff:7f00:1]), ::1 and the
 * unspecified 0.0.0.0 and [::]: an address that names whichever machine runs the command.
 */
function isLoopback(url: URL): boolean {
  const host = url.hostname.replace(/\.$/, '').toLowerCase();
  return host === 'localhost' || host.endsWith('.localhost') || host === '[::1]' || host === '[::]' || host === '0.0.0.0'
    || /^127(\.\d{1,3}){3}$/.test(host) || /^\[::ffff:7f[\da-f]{2}:[\da-f]{1,4}\]$/.test(host);
}

function edgeAddress(raw: string): URL | null {
  const address = raw.trim();
  if (!URL.canParse(address) || /[?#]/.test(address)) return null;
  const url = new URL(address);
  return (url.protocol === 'http:' || url.protocol === 'https:') && !url.username && !url.password ? url : null;
}

/** Where the copied command points the Edge: server.public_url, else the console's own address unless it is loopback, else what the admin typed. */
export function edgeCommandServer(browser: URL, configured: string, entered: string): URL | null {
  const server = edgeAddress(configured);
  if (server) return server;
  if (!isLoopback(browser)) return browser;
  const manual = edgeAddress(entered);
  return manual && !isLoopback(manual) ? manual : null;
}

const shellArgument = (value: string) => "'" + value.replaceAll("'", "'\"'\"'") + "'";

export function edgeCommandPrefix(server: URL): string {
  const base = server.href.replace(/\/+$/, '');
  return `curl -fsSLg ${shellArgument(base + '/api/v1/devices/edge/install.sh')} | sudo sh -s -- --server ${shellArgument(base)}`;
}

/** The command that upgrades an enrolled host's Edge in place: no token, grants and credential kept. */
function UpgradeCommand({ server }: { server: URL }) {
  const { t } = useTranslation('devices');
  const recommended = useDevices().data?.recommended_edge;
  const [copyFailed, setCopyFailed] = useState(false);
  const insecure = server.protocol === 'http:';
  const command = `${edgeCommandPrefix(server)} --upgrade${insecure ? ' --insecure' : ''}`;
  const copy = async () => {
    const ok = await copyToClipboard(command);
    setCopyFailed(!ok);
    if (ok) toast({ title: t('edge.copied'), tone: 'ok' });
  };
  return (
    <div className="flex flex-col gap-3 px-4 py-3.5">
      {insecure && <WarningBanner title={t('edge.insecureTitle')}>{t('edge.insecureBody')}</WarningBanner>}
      <pre tabIndex={0} aria-label={t('edge.upgrade.commandLabel')} className="whitespace-pre-wrap break-words rounded-lg border border-line bg-code-bg px-3 py-2.5 font-mono text-xs leading-5 text-code-fg">{command}</pre>
      {recommended && <p className="text-[13px] text-muted">{t('edge.upgrade.recommended', { version: recommended })}</p>}
      {copyFailed && <p role="alert" className="text-[13px] text-warn">{t('edge.copyFailed')}</p>}
      <div className="flex flex-wrap gap-2"><Button variant="primary" onClick={() => void copy()}>{t('edge.copy')}</Button></div>
    </div>
  );
}

/** Enrollment of new machines: the install command with a one-time token, and a count of what is already enrolled. */
export function EdgeSection() {
  const { t } = useTranslation('devices');
  const { t: common } = useTranslation('common');
  const me = useMe();
  const info = useSystemInfo();
  const devices = useDevices();
  const create = useCreateEnrollmentToken();
  const kubeCreate = useCreateEnrollmentToken();
  const [copyFailed, setCopyFailed] = useState(false);
  const [grants, setGrants] = useState<Grants>(defaultGrants);
  const [enteredAddress, setEnteredAddress] = useState('');
  const [kubeNodes, setKubeNodes] = useState('');
  const [kubeSocket, setKubeSocket] = useState('');
  const isAdmin = me.data?.role === 'admin';
  // The token lives in the mutation result only: never in the URL, storage or logs.
  const issued = create.data;
  const configured = info.data?.public_url ?? '';
  const browser = new URL(window.location.origin);
  const needsAddress = !info.isPending && !edgeAddress(configured) && isLoopback(browser);
  const server = info.isPending ? null : edgeCommandServer(browser, configured, enteredAddress);
  const insecure = server?.protocol === 'http:';
  const tokenPlaceholder = t('edge.tokenPlaceholder');
  const userPlaceholder = t('edge.grants.userPlaceholder');
  const prefix = server ? `${edgeCommandPrefix(server)} --token ` : '';
  const suffix = `${insecure ? ' --insecure' : ''}${grantFlags(grants, userPlaceholder)}`;
  const command = `${prefix}${issued?.token ?? tokenPlaceholder}${suffix}`;
  const incomplete =
    (grants.actions && (!!badItem('units', grants.units) || !!badItem('cleanDirs', grants.cleanDirs))) ||
    !!badItem('certTargets', grants.certTargets) ||
    (grants.terminal && (!grants.terminalUser.trim() || !!terminalUserProblem(grants))) ||
    (grants.containers && !!socketProblem(grants.socket));

  const copyCommand = async () => {
    const ok = await copyToClipboard(command);
    setCopyFailed(!ok);
    if (ok) toast({ title: t('edge.copied'), tone: 'ok' });
  };
  const generate = () => {
    setCopyFailed(false);
    create.mutate();
  };
  const onTokenRevoked = (id: number) => {
    if (create.data?.id === id) {
      create.reset();
      setCopyFailed(false);
    }
    if (kubeCreate.data?.id === id) kubeCreate.reset();
  };

  const online = devices.data?.items.filter(device => device.status === 'online').length ?? 0;

  const addressField = needsAddress && (
    <div className="flex flex-col gap-1.5">
      {isAdmin && (
        <label className="flex flex-col gap-1 text-[13px] font-medium">
          {t('edge.serverAddress')}
          <Input value={enteredAddress} onChange={event => setEnteredAddress(event.target.value)} aria-invalid={!!enteredAddress.trim() && !server} placeholder="https://picus.example.com" spellCheck={false} className="font-mono" />
        </label>
      )}
      <p className="text-[13px] text-muted">{t('edge.serverAddressHint')}</p>
    </div>
  );

  return (
    <div className="flex max-w-[1120px] flex-col gap-4">
      <Panel title={<span className="inline-flex items-center gap-1">{t('edge.enrollTitle')}<InfoTip>{t('edge.requirement')}</InfoTip></span>}>
        <Tabs defaultValue="host">
          <TabsList aria-label={t('edge.methods.label')} className="px-[var(--panel-gutter)]">
            <TabsTrigger value="host" className="motion-fast transition-colors">{t('edge.methods.host')}</TabsTrigger>
            <TabsTrigger value="kubernetes" className="motion-fast transition-colors">{t('edge.methods.kubernetes')}</TabsTrigger>
            <TabsTrigger value="upgrade" className="motion-fast transition-colors">{t('edge.methods.upgrade')}</TabsTrigger>
          </TabsList>
          <TabsContent value="host" className="pt-0!">
            <div className="flex flex-col gap-3 px-4 py-3.5">
              {addressField}
              {insecure && <WarningBanner title={t('edge.insecureTitle')}>{t('edge.insecureBody')}</WarningBanner>}
              {server && <pre tabIndex={0} aria-label={t('edge.commandLabel')} className="whitespace-pre-wrap break-words rounded-lg border border-line bg-code-bg px-3 py-2.5 font-mono text-xs leading-5 text-code-fg">
                {prefix}
                {issued ? <span className="break-all">{issued.token}</span> : <span className="whitespace-nowrap">{tokenPlaceholder}</span>}
                {grants.terminal && !grants.terminalUser.trim()
                  ? suffix.split(userPlaceholder).map((part, i) => (i === 0 ? part : <span key={i}><span className="whitespace-nowrap">{userPlaceholder}</span>{part}</span>))
                  : suffix}
              </pre>}
              <GrantOptions grants={grants} onChange={setGrants} disabled={!isAdmin} />
              {issued && (
                <p role="status" className="ui-reveal text-[13px] leading-5">{t('edge.tokenNote', { time: formatAt(issued.expires_at, info.data?.site.timezone) })}</p>
              )}
              {issued && copyFailed && <p role="alert" className="text-[13px] text-warn">{t('edge.copyFailed')}</p>}
              {create.isError && <p role="alert" className="text-[13px] text-bad">{create.error.message}</p>}
              {me.data && !isAdmin && <p className="text-[13px] text-muted">{t('edge.adminOnly')}</p>}
              {isAdmin && (
                <div className="flex flex-wrap gap-2">
                  <Button variant="primary" disabled={!server || create.isPending} onClick={generate}>{create.isPending ? t('edge.generating') : issued ? t('edge.regenerate') : t('edge.generate')}</Button>
                  {issued && <Button disabled={!server || incomplete} onClick={() => void copyCommand()}>{t('edge.copy')}</Button>}
                </div>
              )}
            </div>
          </TabsContent>
          <TabsContent value="kubernetes" className="pt-0!">
            <KubernetesInstall create={kubeCreate} nodes={kubeNodes} onNodesChange={setKubeNodes} socket={kubeSocket} onSocketChange={setKubeSocket} />
          </TabsContent>
          <TabsContent value="upgrade" className="pt-0!">
            {addressField && <div className="px-4 pt-3.5">{addressField}</div>}
            {server && <UpgradeCommand server={server} />}
          </TabsContent>
        </Tabs>
      </Panel>

      {isAdmin && <EnrollmentTokens onRevoked={onTokenRevoked} />}

      <Panel title={t('edge.enrolledTitle')} actions={<Link to="/devices" className="motion-fast text-[13px] font-semibold text-accent-fg transition-colors hover:text-accent-text">{t('edge.viewAll')}</Link>}>
        {devices.isPending && (
          <div role="status" aria-label={common('loading')} className="p-4">
            <span aria-hidden className="ui-skeleton block h-5 w-40 rounded-md" />
          </div>
        )}
        {devices.isError && !devices.data && (
          <EmptyState tone="bad" title={t('list.loadFailed', { reason: devices.error.message })} action={<Button onClick={() => void devices.refetch()}>{t('list.retry')}</Button>} />
        )}
        {devices.data && <p className="px-4 py-3.5 text-[13px]">{t('edge.summary', { count: devices.data.total, online })}</p>}
      </Panel>
    </div>
  );
}
