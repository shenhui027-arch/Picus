import { useQueryClient } from '@tanstack/react-query';
import { ChevronRight } from 'lucide-react';
import { useId, useState } from 'react';
import { useTranslation } from 'react-i18next';
import type { ApiError } from '../../lib/api';
import { formatNumber, formatRecent } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { Badge, Button, Dialog, DialogContent, DialogFooter, Expand, Spinner, StatusDot, Switch, Table, TBody, Td, Tooltip, Tr, type Tone } from '../../ui';
import { unreadableConnections, useDevices } from '../devices/api';
import { ConnectionsCommands } from '../devices/ConnectionsCommands';
import { useSkillToolRuns, useSkillToolToggle, type Skill, type SkillTool, type SkillToolParam, type SkillToolRun } from './api';

type RowError = { kind: 'changed' } | { kind: 'blocked' } | { kind: 'error'; error: ApiError };

const runStatusTone: Record<SkillToolRun['status'], Tone> = {
  ok: 'ok',
  failed: 'bad',
  timeout: 'warn',
  refused: 'neutral',
  unknown: 'warn',
};

const notGrantedPrefixes = ['not_granted', 'skill_scripts_disabled', 'containers_disabled'];
const configPrefixes = [
  'permission_denied',
  'connections_unreadable',
  'cannot_switch_user',
  'unknown_connection',
  'ambiguous_connection',
];

function paramConstraint(param: SkillToolParam): string {
  if (param.type === 'int') return param.min !== 0 || param.max !== 0 ? `${param.min}–${param.max}` : '';
  if (param.type === 'enum') return param.values.join(' | ');
  if (param.type === 'string') return param.pattern;
  return '';
}

function refusedReasonKey(detail: string): 'disabled' | 'notGranted' | 'edgeOutdated' | 'offline' | 'busy' | 'config' | 'notApplicable' {
  // Skill tools are on by default: a host refuses them only when its owner turned them off.
  if (detail.startsWith('skill_tools_disabled')) return 'disabled';
  if (notGrantedPrefixes.some(prefix => detail.startsWith(prefix))) return 'notGranted';
  if (detail.startsWith('edge_outdated')) return 'edgeOutdated';
  if (detail.startsWith('offline')) return 'offline';
  if (detail.startsWith('busy')) return 'busy';
  if (configPrefixes.some(prefix => detail.startsWith(prefix))) return 'config';
  return 'notApplicable';
}

function formatRunArgs(args: Record<string, unknown> | null | undefined): string | undefined {
  if (!args) return undefined;
  const entries = Object.entries(args);
  if (entries.length === 0) return undefined;
  return entries
    .map(([key, value]) => `${key}=${typeof value === 'string' || typeof value === 'number' || typeof value === 'boolean' ? String(value) : JSON.stringify(value)}`)
    .join(' ');
}

function ToolRow({
  skillName,
  tool,
  isAdmin,
  timezone,
  expanded,
  onToggleExpand,
  onExpand,
}: {
  skillName: string;
  tool: SkillTool;
  isAdmin: boolean;
  timezone: string | undefined;
  expanded: boolean;
  onToggleExpand: () => void;
  onExpand: () => void;
}) {
  const { t } = useTranslation('skills', { keyPrefix: 'tools' });
  const { t: tc } = useTranslation('skills');
  const client = useQueryClient();
  const toggle = useSkillToolToggle(skillName);
  const runsQuery = useSkillToolRuns(skillName, tool, expanded && tool.runs > 0);
  const [confirming, setConfirming] = useState(false);
  const [rowError, setRowError] = useState<RowError | null>(null);
  const [dialogError, setDialogError] = useState<ApiError | null>(null);
  const panelID = useId();

  const enabled = tool.blocked ? false : toggle.isPending ? toggle.variables.enabled : tool.enabled;
  const title = tool.title || tool.name;
  const errorMessage =
    rowError?.kind === 'changed'
      ? t('changed')
      : rowError?.kind === 'blocked'
        ? t('blocked')
        : rowError?.kind === 'error'
          ? rowError.error.message
          : '';
  const updatedMeta = [tool.updated_by, tool.updated_at ? formatRecent(tool.updated_at, timezone) : ''].filter(Boolean).join(' ');
  const runItems = (runsQuery.data?.items ?? []).slice(0, 20);

  function runToggle(next: boolean) {
    setRowError(null);
    toggle.mutate(
      { tool: tool.name, enabled: next, hash: tool.hash },
      {
        onError: error => {
          if (error.code === 'skills.tool_changed') {
            setRowError({ kind: 'changed' });
            void client.invalidateQueries({ queryKey: ['skills'] });
          } else if (error.code === 'skills.tool_unsafe') {
            setRowError({ kind: 'blocked' });
            void client.invalidateQueries({ queryKey: ['skills'] });
          } else {
            setRowError({ kind: 'error', error });
          }
        },
      },
    );
  }

  function confirmScriptEnable() {
    if (toggle.isPending) return;
    setDialogError(null);
    setRowError(null);
    toggle.mutate(
      { tool: tool.name, enabled: true, hash: tool.hash },
      {
        onSuccess: () => {
          setConfirming(false);
        },
        onError: error => {
          if (error.code === 'skills.tool_changed') {
            setConfirming(false);
            setRowError({ kind: 'changed' });
            void client.invalidateQueries({ queryKey: ['skills'] });
          } else if (error.code === 'skills.tool_unsafe') {
            setConfirming(false);
            setRowError({ kind: 'blocked' });
            void client.invalidateQueries({ queryKey: ['skills'] });
          } else {
            setDialogError(error);
          }
        },
      },
    );
  }

  return (
    <div className="flex flex-col">
      <div className={`motion-fast flex items-center gap-3 pr-3.5 transition-colors ${expanded ? '' : 'hover:bg-panel-2/40'}`}>
        <button
          type="button"
          aria-expanded={expanded}
          aria-controls={panelID}
          onClick={onToggleExpand}
          className="flex min-w-0 flex-1 items-start gap-2 rounded-md py-2.5 pl-3.5 text-left focus-visible:-outline-offset-2"
        >
          <ChevronRight size={15} aria-hidden className={`motion-base mt-0.5 shrink-0 text-dim transition-transform ${expanded ? 'rotate-90' : ''}`} />
          <span className="flex min-w-0 flex-1 flex-col gap-1">
            <span className="flex min-w-0 flex-wrap items-baseline gap-x-2 gap-y-0.5">
              <span className={`min-w-0 text-[13px] font-medium leading-5 text-fg ${title === tool.name ? 'break-all font-mono' : 'break-words'}`}>
                {title}
              </span>
              {title !== tool.name && <code className="min-w-0 break-all font-mono text-xs text-dim">{tool.name}</code>}
            </span>
            <span className="flex flex-wrap items-center gap-1.5">
              {tool.component && <Badge tone="neutral">{tool.component}</Badge>}
              <Badge tone="neutral">{t(`kind.${tool.kind}`)}</Badge>
              {tool.blocked && <Badge tone="bad">{t('blocked')}</Badge>}
              {tool.stale && !enabled && <Badge tone="warn">{t('stale')}</Badge>}
              {tool.last_run_at && (
                <span className="ml-0.5 text-xs tabular-nums text-dim">
                  {t('lastRun', { time: formatRecent(tool.last_run_at, timezone) })}
                </span>
              )}
            </span>
          </span>
        </button>
        {isAdmin ? (
          <Switch
            checked={enabled}
            disabled={tool.blocked || toggle.isPending}
            aria-label={t('enableNamed', { name: title })}
            onCheckedChange={next => {
              if (tool.blocked || toggle.isPending) return;
              setRowError(null);
              if (next && tool.kind === 'script' && !tool.enabled) {
                setDialogError(null);
                onExpand();
                setConfirming(true);
                return;
              }
              runToggle(next);
            }}
          />
        ) : (
          <span className={`inline-flex shrink-0 items-center gap-1.5 text-xs font-medium ${!tool.blocked && tool.enabled ? 'text-ok' : 'text-dim'}`}>
            <StatusDot size="xs" tone={!tool.blocked && tool.enabled ? 'ok' : 'neutral'} />
            {!tool.blocked && tool.enabled ? tc('state.enabled') : tc('state.disabled')}
          </span>
        )}
      </div>

      {errorMessage && (
        <p role="alert" className="ui-reveal m-0 pb-2 pl-[37px] pr-3.5 text-xs leading-5 text-bad">
          {errorMessage}
        </p>
      )}

      <Expand open={expanded} id={panelID}>
        <div className="flex flex-col gap-3 pb-3 pl-[37px] pr-3.5 pt-0.5">
          {tool.description && <p className="m-0 whitespace-pre-line text-[13px] leading-5 text-fg">{tool.description}</p>}
          {tool.params.length > 0 && (
            <div className="flex flex-col gap-1.5">
              <h4 className="m-0 text-xs font-medium text-dim">{t('params')}</h4>
              <div className="overflow-x-auto rounded-md border border-line bg-bg/60">
                <Table aria-label={t('params')} className="text-xs">
                  <TBody>
                    {tool.params.map(param => {
                      const constraint = paramConstraint(param);
                      return (
                        <Tr key={param.name} className="align-top first:border-t-0">
                          <Td className="whitespace-nowrap py-2 first:pl-3 last:pr-3 font-mono font-medium text-fg">{param.name}</Td>
                          <Td className="whitespace-nowrap py-2 font-mono text-dim">{param.type}</Td>
                          <Td className="whitespace-nowrap py-2">
                            {param.required && <span className="font-medium text-accent-text">{t('required')}</span>}
                          </Td>
                          <Td className={`py-2 font-mono text-code-fg ${constraint ? 'min-w-[140px] break-words' : ''}`}>
                            {constraint}
                          </Td>
                          <Td className="min-w-[180px] py-2 first:pl-3 last:pr-3 text-muted">{param.description}</Td>
                        </Tr>
                      );
                    })}
                  </TBody>
                </Table>
              </div>
            </div>
          )}
          {tool.checks.length > 0 && (
            <div className="flex flex-col gap-1.5">
              <h4 className="m-0 text-xs font-medium text-dim">{t('checks')}</h4>
              <ul className="m-0 flex list-none flex-col divide-y divide-panel-2 rounded-md border border-bad/35 bg-bg/60 p-0 text-xs leading-5">
                {tool.checks.map((check, index) => (
                  <li key={`${check.line}-${check.rule}-${index}`} className="flex items-baseline gap-2.5 px-3 py-1.5">
                    <span className="shrink-0 whitespace-nowrap font-mono tabular-nums text-dim">{t('line', { n: check.line })}</span>
                    <span className="shrink-0 whitespace-nowrap font-medium text-bad">{t(`rule.${check.rule}`, { defaultValue: check.rule })}</span>
                    <Tooltip content={check.text} disabled={!check.text}>
                      <code className="min-w-0 flex-1 truncate font-mono text-code-fg">{check.text}</code>
                    </Tooltip>
                  </li>
                ))}
              </ul>
            </div>
          )}
          {tool.content && (
            <pre
              tabIndex={0}
              aria-label={t('content')}
              className="m-0 max-h-[320px] overflow-x-auto overflow-y-auto rounded-md bg-panel-2 px-3 py-2.5 font-mono text-xs leading-5 text-code-fg"
            >
              {tool.content}
            </pre>
          )}
          <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-dim">
            <span className="tabular-nums">{t('timeout', { n: tool.timeout_seconds })}</span>
            <span aria-hidden>·</span>
            <span className="tabular-nums">{t('output', { n: tool.max_output_kb })}</span>
            {tool.runtimes.length > 0 && (
              <>
                <span aria-hidden>·</span>
                <span>{tool.runtimes.map(rt => t(`runtime.${rt}`)).join(' / ')}</span>
              </>
            )}
            {updatedMeta && (
              <>
                <span aria-hidden>·</span>
                <span className="tabular-nums">{updatedMeta}</span>
              </>
            )}
          </div>
          {tool.runs > 0 && (
            <div className="flex flex-col gap-1.5">
              <div className="flex items-center gap-1.5">
                <h4 className="m-0 text-xs font-medium text-dim">{t('runs')}</h4>
                <span className="text-xs tabular-nums text-dim">{formatNumber(tool.runs)}</span>
              </div>
              {runsQuery.isPending && (
                <div role="status" aria-label={tc('common:loading')} className="flex flex-col gap-1.5">
                  <span aria-hidden className="ui-skeleton h-5 w-full rounded" />
                  <span aria-hidden className="ui-skeleton h-5 w-4/5 rounded" />
                </div>
              )}
              {runsQuery.isError && (
                <div role="alert" className="flex flex-wrap items-center gap-2 text-xs">
                  <span className="text-bad">{runsQuery.error.message}</span>
                  <Button size="sm" onClick={() => void runsQuery.refetch()}>
                    {tc('retry')}
                  </Button>
                </div>
              )}
              {runItems.length > 0 && (
                <ul className="m-0 flex max-h-[240px] list-none flex-col divide-y divide-panel-2 overflow-y-auto rounded-md border border-line bg-bg/60 p-0 text-xs leading-5">
                  {runItems.map(run => {
                    const target = run.container ? (run.host ? `${run.host} / ${run.container}` : run.container) : run.host;
                    const argsText = formatRunArgs(run.args);
                    return (
                      <Tooltip key={run.id} content={argsText} disabled={!argsText}>
                        <li className="flex items-center gap-2 px-3 py-1.5">
                          <span className="shrink-0 whitespace-nowrap tabular-nums text-dim">
                            {formatRecent(run.created_at, timezone)}
                          </span>
                          {target && <span className="min-w-0 truncate font-mono text-fg">{target}</span>}
                          <Badge tone={runStatusTone[run.status]}>{t(`runStatus.${run.status}`)}</Badge>
                          {run.status === 'refused' ? (
                            <Tooltip content={run.detail} disabled={!run.detail}>
                              <span className="shrink-0 whitespace-nowrap text-dim">
                                {t(`refused.${refusedReasonKey(run.detail)}`)}
                              </span>
                            </Tooltip>
                          ) : run.status !== 'unknown' ? (
                            <span className="shrink-0 whitespace-nowrap tabular-nums text-dim">
                              {t('durationMs', { value: formatNumber(run.duration_ms) })}
                            </span>
                          ) : null}
                          {run.actor && <span className="ml-auto max-w-[10rem] shrink-0 truncate text-dim">{run.actor}</span>}
                        </li>
                      </Tooltip>
                    );
                  })}
                </ul>
              )}
            </div>
          )}
        </div>
      </Expand>

      {isAdmin && tool.kind === 'script' && !tool.blocked && (
        <Dialog
          open={confirming}
          onOpenChange={next => {
            if (!next && !toggle.isPending) {
              setDialogError(null);
              setConfirming(false);
            }
          }}
        >
          <DialogContent
            size="lg"
            title={t('confirmScriptTitle', { name: title })}
            description={t('confirmScriptBody')}
            onEscapeKeyDown={event => toggle.isPending && event.preventDefault()}
            onInteractOutside={event => toggle.isPending && event.preventDefault()}
          >
            {tool.content && (
              <pre
                tabIndex={0}
                aria-label={t('content')}
                className="m-0 max-h-[240px] overflow-x-auto overflow-y-auto rounded-md bg-panel-2 px-3 py-2.5 font-mono text-xs leading-5 text-code-fg"
              >
                {tool.content}
              </pre>
            )}
            {dialogError && (
              <p role="alert" className="ui-reveal m-0 text-[13px] text-bad">
                {dialogError.message}
              </p>
            )}
            <DialogFooter>
              <Button
                data-autofocus
                disabled={toggle.isPending}
                onClick={() => {
                  setDialogError(null);
                  setConfirming(false);
                }}
              >
                {tc('cancel')}
              </Button>
              <Button variant="primary" disabled={toggle.isPending} onClick={confirmScriptEnable}>
                {toggle.isPending && <Spinner />}
                {toggle.isPending ? t('enabling') : t('confirmEnable')}
              </Button>
            </DialogFooter>
          </DialogContent>
        </Dialog>
      )}
    </div>
  );
}

/**
 * Hosts that granted skill tools but whose Edge could not load its connections file: every host tool
 * there is refused until the owner fixes it, so this says so before a run fails.
 */
function ConnectionsHint() {
  const { t } = useTranslation('skills', { keyPrefix: 'tools' });
  const hosts = unreadableConnections(useDevices().data?.items ?? []);
  if (hosts.length === 0) return null;
  return (
    <Tooltip
      content={
        <span className="flex flex-col gap-1.5">
          <ul className="m-0 flex list-none flex-col gap-0.5 p-0">
            {hosts.map(h => (
              <li key={h.id}><span className="font-medium">{h.name}</span> · {h.error}</li>
            ))}
          </ul>
          <ConnectionsCommands lead={t('connectionsFix')} />
        </span>
      }
    >
      <span tabIndex={0} className="ui-reveal inline-flex rounded-sm outline-offset-2">
        <Badge tone="warn">{t('connectionsUnreadable', { count: hosts.length })}</Badge>
      </span>
    </Tooltip>
  );
}

/** Tools declared in a skill's `tools.yaml`, each auditable and toggleable on its own. */
export function SkillTools({ skill, isAdmin }: { skill: Skill; isAdmin: boolean }) {
  const { t } = useTranslation('skills', { keyPrefix: 'tools' });
  const timezone = useTimezone();
  const [expanded, setExpanded] = useState<Set<string>>(() => new Set());

  if (skill.skill_tools.length === 0) return null;

  const enabledCount = skill.skill_tools.filter(tool => tool.enabled && !tool.blocked).length;
  // Only a tool run on the host itself reads the connections file; one in a container uses the container's defaults.
  const onHost = skill.skill_tools.some(tool => !tool.runtimes?.length || tool.runtimes.includes('process'));

  function toggleExpand(name: string) {
    setExpanded(current => {
      const next = new Set(current);
      if (next.has(name)) next.delete(name);
      else next.add(name);
      return next;
    });
  }

  function expandOne(name: string) {
    setExpanded(current => {
      if (current.has(name)) return current;
      const next = new Set(current);
      next.add(name);
      return next;
    });
  }

  return (
    <section className="flex flex-col gap-2">
      <div className="flex items-center justify-between gap-2">
        <h3 className="text-xs font-medium text-dim">{t('heading')}</h3>
        <span className="flex items-center gap-2">
          {onHost && <ConnectionsHint />}
          <span className="text-xs tabular-nums text-dim">
            {formatNumber(enabledCount)} / {formatNumber(skill.skill_tools.length)}
          </span>
        </span>
      </div>
      <div className="flex flex-col divide-y divide-panel-2 rounded-lg border border-line bg-bg/40">
        {skill.skill_tools.map(tool => (
          <ToolRow
            key={tool.name}
            skillName={skill.name}
            tool={tool}
            isAdmin={isAdmin}
            timezone={timezone}
            expanded={expanded.has(tool.name)}
            onToggleExpand={() => toggleExpand(tool.name)}
            onExpand={() => expandOne(tool.name)}
          />
        ))}
      </div>
    </section>
  );
}
