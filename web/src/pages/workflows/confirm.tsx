import { ShieldAlert } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { ApiError } from '../../lib/api';
import { Badge, Button, Dialog, DialogContent, DialogFooter, Spinner, toast } from '../../ui';
import { cx } from '../../ui/cx';
import { isMcp, RiskBadge, useActionName } from '../actions/parts';
import { useDevices } from '../devices/api';
import { useCatalog, useSetEnabled, useWorkflow, type Catalog, type Definition, type Issue, type Step } from './api';
import { diffDefinitions, plainRefs, type DefinitionDiff } from './model';
import { McpProposal, RefreshWarning, triggerIcons, TypeMark, useIssueText, useStepSummary, useTriggerSummary } from './parts';

/** Review the exact write tool or device action before enabling the workflow. */
function ProposeLine({ step, catalog }: { step: Extract<Step, { type: 'propose' }>; catalog: Catalog | undefined }) {
  const { t } = useTranslation('workflows');
  const actionName = useActionName();
  const mcp = isMcp(step.config);
  const devices = useDevices(!mcp);
  if (mcp) return <div className="mt-1.5"><McpProposal config={step.config} /></div>;
  const { action, device_id: device } = step.config;
  const params = Object.entries(step.config.params ?? {});
  const risk = catalog?.actions.find(item => item.id === action)?.risk;
  const deviceText = typeof device === 'string' ? plainRefs(device) : devices.data?.items.find(item => item.id === device)?.name ?? `#${device}`;
  return (
    <div className="mt-1.5 flex flex-col gap-1 rounded-md border border-warn/40 bg-warn-soft px-2.5 py-1.5 text-xs">
      <span className="flex flex-wrap items-center gap-1.5 text-fg">
        <ShieldAlert size={13} aria-hidden className="shrink-0 text-warn" />
        <span className="font-semibold">{actionName(action)}</span>
        {risk && <RiskBadge risk={risk} />}
        <span className="text-muted">{t('confirm.on', { device: deviceText })}</span>
      </span>
      {params.length > 0 && (
        <span className="break-all font-mono text-[11px] text-code-fg">{params.map(([name, value]) => `${name}=${plainRefs(value)}`).join('  ')}</span>
      )}
    </div>
  );
}

/**
 * What a definition does, as someone signing off on it needs to see: the trigger, then every step
 * with a line of what it is set to; proposals in full. With `diff`, what changed is marked.
 */
function DefinitionSummary({ definition, catalog, diff }: { definition: Definition; catalog: Catalog | undefined; diff?: DefinitionDiff }) {
  const { t } = useTranslation('workflows');
  const triggerSummary = useTriggerSummary();
  const summary = useStepSummary(catalog);
  const Icon = triggerIcons[definition.trigger.type];
  const mark = (id: string) => (diff?.added.has(id) ? <Badge tone="ok">{t('confirm.added')}</Badge> : diff?.changed.has(id) ? <Badge tone="warn">{t('confirm.changed')}</Badge> : null);
  return (
    <div className="flex flex-col gap-2">
      <p className="m-0 flex items-center gap-2 rounded-lg border border-line bg-bg px-3 py-2 text-[13px]">
        <Icon size={14} aria-hidden className="shrink-0 text-wf-trigger" />
        <span className="font-medium">{t(`trigger.type.${definition.trigger.type}`)}</span>
        <span className="min-w-0 flex-1 truncate text-muted">{triggerSummary(definition.trigger)}</span>
        {diff?.trigger && <Badge tone="warn">{t('confirm.changed')}</Badge>}
      </p>
      <ol className="m-0 flex list-none flex-col gap-1 p-0">
        {definition.steps.map(step => (
          <li key={step.id} className={cx('rounded-lg border px-3 py-2', diff?.added.has(step.id) || diff?.changed.has(step.id) ? 'border-line-strong bg-panel-2' : 'border-line')}>
            <div className="flex items-center gap-2.5">
              <TypeMark type={step.type} size="sm" />
              <div className="min-w-0 flex-1">
                <p className="m-0 truncate text-[13px] font-medium leading-5">{step.name}</p>
                <p className="m-0 truncate text-xs leading-4 text-muted">{summary(step)}</p>
              </div>
              {mark(step.id)}
            </div>
            {step.type === 'propose' && <ProposeLine step={step} catalog={catalog} />}
          </li>
        ))}
        {diff?.removed.map(step => (
          <li key={`removed-${step.id}`} className="flex items-center gap-2.5 rounded-lg border border-dashed border-line px-3 py-2 opacity-70">
            <TypeMark type={step.type} size="sm" />
            <p className="m-0 min-w-0 flex-1 truncate text-[13px] leading-5 text-muted line-through">{step.name}</p>
            <Badge tone="bad">{t('confirm.removed')}</Badge>
          </li>
        ))}
      </ol>
      {diff?.edges && !diff.added.size && !diff.removed.length && <p className="m-0 text-xs text-warn">{t('confirm.rewired')}</p>}
    </div>
  );
}

/**
 * Turning a trigger on: the workflow will run unattended on the enabler's name, so the definition
 * that will run is shown first, and the version shown is the one enabled.
 */
export function EnableDialog({ workflowID, open, onClose }: { workflowID: number | null; open: boolean; onClose: () => void }) {
  const { t } = useTranslation('workflows');
  const issueText = useIssueText();
  const workflow = useWorkflow(open ? workflowID : null);
  const catalog = useCatalog();
  const setEnabled = useSetEnabled();
  const data = workflow.data;
  const error = setEnabled.error instanceof ApiError ? setEnabled.error : null;
  const conflict = error?.code === 'workflows.version_conflict';
  // The saved version cannot run unattended as it is (a channel switched off since): which step, and why.
  const issues = error?.code === 'workflows.invalid' && Array.isArray(error.details?.issues) ? error.details.issues as Issue[] : [];
  const stepName = (id: string) => data?.definition?.steps.find(step => step.id === id)?.name || id;
  const close = () => { setEnabled.reset(); onClose(); };
  const enable = () => {
    if (!data || workflow.isError || workflow.isPaused) return;
    setEnabled.mutate({ id: data.id, enabled: true, version: data.version }, {
      onSuccess: () => { toast({ title: t('list.enabledToast', { name: data.name }), tone: 'ok' }); close(); },
      // Someone saved a newer version meanwhile: show that one instead, and let the person look again.
      onError: failure => { if (failure instanceof ApiError && failure.code === 'workflows.version_conflict') void workflow.refetch(); },
    });
  };
  return (
    <Dialog open={open} onOpenChange={next => { if (!next) close(); }}>
      <DialogContent size="lg" title={data ? t('confirm.enableTitle', { name: data.name }) : t('loading')} description={t('confirm.enableText')}>
        {workflow.isPending && <div className="grid h-24 place-items-center"><Spinner size={16} /></div>}
        {(workflow.isError || workflow.isPaused) && data && <RefreshWarning query={workflow} />}
        {workflow.isError && !data && <p role="alert" className="m-0 text-[13px] text-bad">{workflow.error.message}</p>}
        {data?.definition && <DefinitionSummary definition={data.definition} catalog={catalog.data} />}
        {setEnabled.isError && (issues.length > 0 ? (
          <ul role="alert" className="ui-reveal m-0 flex list-none flex-col gap-1 p-0 text-[13px] text-bad">
            {issues.map((issue, index) => <li key={index}>{issue.step ? t('confirm.stepIssue', { step: stepName(issue.step), issue: issueText(issue) }) : issueText(issue)}</li>)}
          </ul>
        ) : (
          <p role="alert" className="ui-reveal m-0 text-[13px] text-bad">{conflict ? t('confirm.conflict') : setEnabled.error.message}</p>
        ))}
        <DialogFooter>
          <Button onClick={close}>{t('cancel')}</Button>
          <Button variant="primary" disabled={!data?.definition || setEnabled.isPending || workflow.isFetching || workflow.isError || workflow.isPaused} onClick={enable}>
            {setEnabled.isPending && <Spinner />}{data ? t('confirm.enable', { version: data.version }) : t('confirm.enable', { version: '' })}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

/**
 * Saving a changed definition of an enabled workflow: it either stays enabled, now on the saver's
 * name and running the new version, or the trigger goes off. The change is shown against the running version.
 */
export function SaveEnabledDialog({ open, before, after, nextVersion, catalog, pending, onChoose, onClose }: {
  open: boolean;
  before: Definition | undefined;
  after: Definition;
  nextVersion: number;
  catalog: Catalog | undefined;
  pending: boolean;
  onChoose: (keepEnabled: boolean) => void;
  onClose: () => void;
}) {
  const { t } = useTranslation('workflows');
  const diff = before ? diffDefinitions(before, after) : undefined;
  return (
    <Dialog open={open} onOpenChange={next => { if (!next) onClose(); }}>
      <DialogContent size="lg" title={t('confirm.saveTitle', { version: nextVersion })} description={t('confirm.saveText')}>
        <DefinitionSummary definition={after} catalog={catalog} diff={diff} />
        <DialogFooter>
          <Button onClick={onClose}>{t('cancel')}</Button>
          <Button disabled={pending} onClick={() => onChoose(false)}>{t('confirm.saveDisable')}</Button>
          <Button variant="primary" disabled={pending} onClick={() => onChoose(true)}>{pending && <Spinner />}{t('confirm.saveKeep', { version: nextVersion })}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
