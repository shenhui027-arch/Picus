import { ChevronRight } from 'lucide-react';
import { useId, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { useMe, useSystemInfo } from '../../lib/session';
import { Button, EmptyState, InfoTip, Input, Panel, Switch, Tabs, TabsContent, TabsList, TabsTrigger, toast, WarningBanner } from '../../ui';
import { Expand } from '../mcp/parts';
import { useCreateEnrollmentToken, useDevices } from './api';
import { formatAt } from './format';
import { EnrollmentTokens } from './EnrollmentTokens';
import { KubernetesInstall } from './KubernetesInstall';

/** What the machine's owner lets the platform do there; all off unless set here. Each becomes an install flag. */
interface Grants { actions: boolean; units: string; cleanDirs: string; certTargets: string }

/** A list typed with commas or spaces, as the comma-separated value the flag takes. */
const asList = (text: string) => text.split(/[\s,，]+/).filter(Boolean).join(',');
/** A value safe to paste into sh: plain characters as they are, anything else single-quoted. */
const shellWord = (value: string) => (/^[\w@%+=:,./*-]+$/.test(value) && !value.includes('*') ? value : `'${value.replaceAll("'", `'\\''`)}'`);

function grantFlags(grants: Grants): string {
  const flags: string[] = [];
  if (grants.actions) flags.push('--allow-actions');
  const lists: [string, string][] = [['--action-units', grants.units], ['--action-clean-dirs', grants.cleanDirs], ['--inspect-cert-targets', grants.certTargets]];
  for (const [flag, text] of lists) if (asList(text)) flags.push(`${flag} ${shellWord(asList(text))}`);
  return flags.length ? ` ${flags.join(' ')}` : '';
}

/** The optional grants, folded away: by default an Edge only reads. */
function GrantOptions({ grants, onChange }: { grants: Grants; onChange: (grants: Grants) => void }) {
  const { t } = useTranslation('devices', { keyPrefix: 'edge.grants' });
  const [open, setOpen] = useState(false);
  const panelID = useId();
  const actionsID = useId();
  const field = (key: 'units' | 'cleanDirs' | 'certTargets', placeholder: string) => (
    <label className="flex flex-col gap-1 text-[13px]">
      <span className="inline-flex items-center gap-1 font-medium">{t(`${key}`)}<InfoTip>{t(`${key}Hint`)}</InfoTip></span>
      <Input value={grants[key]} onChange={event => onChange({ ...grants, [key]: event.target.value })} placeholder={placeholder} spellCheck={false} className="font-mono" />
    </label>
  );
  return (
    <div className="flex flex-col">
      <button
        type="button" aria-expanded={open} aria-controls={panelID} onClick={() => setOpen(!open)}
        className="motion-fast inline-flex w-fit items-center gap-1 rounded-md text-[13px] font-medium text-muted transition-colors hover:text-fg"
      >
        <ChevronRight size={14} aria-hidden className={`motion-base transition-transform ${open ? 'rotate-90' : ''}`} />
        {t('toggle')}
      </button>
      <Expand open={open} id={panelID}>
        <div className="mt-2 flex flex-col gap-3 rounded-lg border border-line px-3 py-3">
          <div className="flex items-center gap-2 text-[13px]">
            <Switch id={actionsID} checked={grants.actions} onCheckedChange={actions => onChange({ ...grants, actions })} />
            <label htmlFor={actionsID} className="font-medium">{t('actions')}</label>
            <InfoTip>{t('actionsHint')}</InfoTip>
          </div>
          <div className="grid grid-cols-[repeat(auto-fit,minmax(200px,1fr))] gap-3">
            {field('units', 'nginx.service,app-*')}
            {field('cleanDirs', '/var/log/app')}
            {field('certTargets', 'example.com:443')}
          </div>
        </div>
      </Expand>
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
  const [copyFailed, setCopyFailed] = useState(false);
  const [grants, setGrants] = useState<Grants>({ actions: false, units: '', cleanDirs: '', certTargets: '' });
  const isAdmin = me.data?.role === 'admin';
  // The token lives in the mutation result only: never in the URL, storage or logs.
  const issued = create.data;
  const origin = window.location.origin;
  const insecure = window.location.protocol === 'http:';
  const command = `curl -fsSL ${origin}/api/v1/devices/edge/install.sh | sudo sh -s -- --server ${origin} --token ${issued?.token ?? t('edge.tokenPlaceholder')}${insecure ? ' --insecure' : ''}${grantFlags(grants)}`;

  const copyCommand = async () => {
    try {
      await navigator.clipboard.writeText(command);
      setCopyFailed(false);
      toast({ title: t('edge.copied'), tone: 'ok' });
    } catch {
      setCopyFailed(true);
    }
  };
  const generate = () => {
    setCopyFailed(false);
    create.mutate();
  };

  const online = devices.data?.items.filter(device => device.status === 'online').length ?? 0;

  return (
    <div className="flex flex-col gap-4">
      <Panel title={<span className="inline-flex items-center gap-1">{t('edge.enrollTitle')}<InfoTip>{t('edge.requirement')}</InfoTip></span>}>
        <Tabs defaultValue="host">
          <TabsList aria-label={t('edge.methods.label')} className="px-3">
            <TabsTrigger value="host" className="motion-fast transition-colors">{t('edge.methods.host')}</TabsTrigger>
            <TabsTrigger value="kubernetes" className="motion-fast transition-colors">{t('edge.methods.kubernetes')}</TabsTrigger>
          </TabsList>
          <TabsContent value="host" className="pt-0">
            <div className="flex flex-col gap-3 px-4 py-3.5">
              {insecure && <WarningBanner title={t('edge.insecureTitle')}>{t('edge.insecureBody')}</WarningBanner>}
              <pre tabIndex={0} aria-label={t('edge.commandLabel')} className="whitespace-pre-wrap break-all rounded-lg border border-line bg-code-bg px-3 py-2.5 font-mono text-xs leading-5 text-code-fg">{command}</pre>
              <GrantOptions grants={grants} onChange={setGrants} />
              {issued && (
                <p role="status" className="ui-reveal text-[13px] leading-5">{t('edge.tokenNote', { time: formatAt(issued.expires_at, info.data?.site.timezone) })}</p>
              )}
              {copyFailed && <p role="alert" className="text-[13px] text-warn">{t('edge.copyFailed')}</p>}
              {create.isError && <p role="alert" className="text-[13px] text-bad">{create.error.message}</p>}
              {me.data && !isAdmin && <p className="text-[13px] text-muted">{t('edge.adminOnly')}</p>}
              {isAdmin && (
                <div className="flex flex-wrap gap-2">
                  <Button variant="primary" disabled={create.isPending} onClick={generate}>{create.isPending ? t('edge.generating') : issued ? t('edge.regenerate') : t('edge.generate')}</Button>
                  {issued && <Button onClick={() => void copyCommand()}>{t('edge.copy')}</Button>}
                </div>
              )}
            </div>
          </TabsContent>
          <TabsContent value="kubernetes" className="pt-0"><KubernetesInstall /></TabsContent>
        </Tabs>
      </Panel>

      {isAdmin && <EnrollmentTokens />}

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
