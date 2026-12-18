import { Siren, SlidersHorizontal } from 'lucide-react';
import { useEffect, useMemo, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { formatClock, formatNumber } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import {
  Ago, Button, EmptyState, Pagination, PinnedPage, Popover, PopoverContent, PopoverTrigger, SearchBox, Select, SelectContent, SelectGroup, SelectItem, SelectLabel,
  SelectTrigger, SelectValue, SkeletonRows, Table, TabsContent, TBody, Td, Th, THead, ToggleChips, Tooltip, Tr,
} from '../../ui';
import { cx } from '../../ui/cx';
import {
  categories, useFindings, useRules, validLevels,
  type Category, type Finding, type FindingStatus, type Level, type OverviewDevice,
} from './api';
import { CategoryLabel, LevelBadge, useRuleText } from './parts';

const pageSize = 50;
const searchDebounceMs = 300;
export const validStatuses: (FindingStatus | 'all')[] = ['open', 'accepted', 'ignored', 'fixed', 'all'];

function FindingRow({
  finding,
  selected,
  showIncidentColumn,
  onOpen,
}: {
  finding: Finding;
  selected: boolean;
  showIncidentColumn: boolean;
  onOpen: () => void;
}) {
  const { t } = useTranslation('security');
  const ruleText = useRuleText();
  const timezone = useTimezone();
  const stop = (event: { stopPropagation: () => void }) => event.stopPropagation();
  const { title } = ruleText(finding.rule_id, finding.category);
  const firstDiffers = finding.first_seen_at !== finding.last_seen_at;

  return (
    <Tr
      selected={selected}
      aria-selected={selected}
      onClick={onOpen}
      className={cx('motion-fast transition-colors', finding.status !== 'open' && 'opacity-60')}
    >
      <Td className="w-[1%] whitespace-nowrap">
        <LevelBadge level={finding.level} />
      </Td>
      <Td className="w-full min-w-[220px] max-w-0">
        <span className="block truncate font-medium text-fg">{title}</span>
        <span className="block truncate text-xs text-muted">{finding.summary}</span>
      </Td>
      <Td className="w-[1%] whitespace-nowrap">
        <CategoryLabel category={finding.category} />
      </Td>
      <Td className="w-[1%] whitespace-nowrap">
        <Link
          to={`/devices/hosts/${finding.device_id}`}
          onClick={stop}
          className="motion-fast inline-block max-w-[180px] truncate rounded font-mono text-[13px] text-accent-fg transition-colors hover:text-accent-text hover:underline"
        >
          {finding.device_name}
        </Link>
      </Td>
      <Td className="w-[1%] whitespace-nowrap text-right tabular-nums">
        {firstDiffers ? (
          <Tooltip content={`${t('columns.firstSeen')}: ${formatClock(finding.first_seen_at, timezone, true)}`}>
            <span tabIndex={0} data-row-tooltip="" className="inline-flex cursor-help rounded-sm underline decoration-line-strong decoration-dotted underline-offset-2">
              <Ago at={finding.last_seen_at} timezone={timezone} />
            </span>
          </Tooltip>
        ) : (
          <Ago at={finding.last_seen_at} timezone={timezone} />
        )}
      </Td>
      {showIncidentColumn && (
        <Td className="w-[1%] whitespace-nowrap text-right">
          {finding.incident_id !== null ? (
            <Tooltip content={t('columns.incidentLink', { id: finding.incident_id })}>
              <Link
                to={`/incidents/${finding.incident_id}`}
                aria-label={t('columns.incidentLink', { id: finding.incident_id })}
                onClick={stop}
                className="motion-fast inline-grid size-7 place-items-center rounded-md text-accent-fg transition-[background-color,color,transform] hover:bg-panel-2 hover:text-accent-text active:scale-95"
              >
                <Siren size={15} aria-hidden />
              </Link>
            </Tooltip>
          ) : null}
        </Td>
      )}
    </Tr>
  );
}

interface FindingsTabProps {
  head: ReactNode;
  devices: OverviewDevice[];
  status: FindingStatus | 'all';
  category?: Category;
  level?: Level;
  deviceId: number | null;
  rule?: string;
  q: string;
  page: number;
  findingId: number | null;
  onUpdateParams: (changes: Record<string, string | null>, replace?: boolean) => void;
}

export function FindingsTab({
  head,
  devices,
  status,
  category,
  level,
  deviceId,
  rule,
  q,
  page,
  findingId,
  onUpdateParams,
}: FindingsTabProps) {
  const { t } = useTranslation('security');
  const ruleText = useRuleText();
  const rules = useRules();

  const [draft, setDraft] = useState(q);
  useEffect(() => setDraft(q), [q]);
  useEffect(() => {
    if (draft.trim() === q) return;
    const timer = window.setTimeout(() => {
      onUpdateParams({ q: draft.trim() || null, page: null }, true);
    }, searchDebounceMs);
    return () => window.clearTimeout(timer);
  }, [draft, q, onUpdateParams]);

  const findings = useFindings({
    deviceId: deviceId ?? undefined,
    status,
    category,
    level,
    rule,
    q: q || undefined,
    limit: pageSize,
    offset: (page - 1) * pageSize,
  });

  const total = findings.data?.total ?? 0;
  const counts = findings.data?.counts;
  const settled = Boolean(findings.data) && !findings.isPlaceholderData;
  const lastPage = Math.max(1, Math.ceil(total / pageSize));

  useEffect(() => {
    if (settled && page > lastPage) {
      onUpdateParams({ page: lastPage === 1 ? null : String(lastPage) }, true);
    }
  }, [settled, page, lastPage, onUpdateParams]);

  const ruleItems = useMemo(() => rules.data?.items ?? [], [rules.data]);
  const groupedRules = useMemo(
    () =>
      categories
        .map(cat => ({ category: cat, items: ruleItems.filter(item => item.category === cat) }))
        .filter(group => group.items.length > 0),
    [ruleItems],
  );
  const ruleKnown = !rule || ruleItems.some(item => item.id === rule);

  const clearFilters = () => {
    setDraft('');
    onUpdateParams({
      status: null,
      category: null,
      level: null,
      device: null,
      rule: null,
      q: null,
      page: null,
    });
  };

  const items = findings.data?.items ?? [];
  const hasIncidentLinks = items.some(item => item.incident_id !== null);
  const secondaryFilterCount = Number(Boolean(category)) + Number(Boolean(level)) + Number(deviceId !== null) + Number(Boolean(rule));
  const isCleanOpen = status === 'open' && deviceId === null && !category && !level && !rule && !q;
  const hasAnyFilter = !isCleanOpen;

  const selectControls = (compact: boolean) => (
    <>
      <Select
        value={category ?? 'all'}
        onValueChange={value => onUpdateParams({ category: value === 'all' ? null : value, page: null })}
      >
        <SelectTrigger aria-label={t('filters.category')} className={compact ? '!h-8 w-auto min-w-[104px] max-w-[150px] bg-panel text-[13px]' : 'w-full bg-panel'}>
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          <SelectItem value="all">{t('filters.allCategories')}</SelectItem>
          {categories.map(cat => (
            <SelectItem key={cat} value={cat}>{t(`category.${cat}`)}</SelectItem>
          ))}
        </SelectContent>
      </Select>

      <Select
        value={level ?? 'all'}
        onValueChange={value => onUpdateParams({ level: value === 'all' ? null : value, page: null })}
      >
        <SelectTrigger aria-label={t('filters.level')} className={compact ? '!h-8 w-auto min-w-[104px] max-w-[160px] bg-panel text-[13px]' : 'w-full bg-panel'}>
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          <SelectItem value="all">{t('filters.allLevels')}</SelectItem>
          {validLevels.map(lvl => (
            <SelectItem key={lvl} value={lvl}>{t(`level.${lvl}`)}</SelectItem>
          ))}
        </SelectContent>
      </Select>

      <Select
        value={deviceId !== null ? String(deviceId) : 'all'}
        onValueChange={value => onUpdateParams({ device: value === 'all' ? null : value, page: null })}
      >
        <SelectTrigger aria-label={t('filters.device')} className={compact ? '!h-8 w-auto min-w-[116px] max-w-[200px] bg-panel text-[13px]' : 'w-full bg-panel'}>
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          <SelectItem value="all">{t('filters.allDevices')}</SelectItem>
          {devices.map(device => (
            <SelectItem key={device.device_id} value={String(device.device_id)}>{device.device_name}</SelectItem>
          ))}
          {deviceId !== null && !devices.some(device => device.device_id === deviceId) && (
            <SelectItem value={String(deviceId)}>#{deviceId}</SelectItem>
          )}
        </SelectContent>
      </Select>

      <Select
        value={rule ?? 'all'}
        onValueChange={value => onUpdateParams({ rule: value === 'all' ? null : value, page: null })}
      >
        <SelectTrigger aria-label={t('filters.rule')} className={compact ? '!h-8 w-auto min-w-[128px] max-w-[230px] bg-panel text-[13px]' : 'w-full bg-panel'}>
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          <SelectItem value="all">{t('filters.allRules')}</SelectItem>
          {groupedRules.map(group => (
            <SelectGroup key={group.category}>
              <SelectLabel>{t(`category.${group.category}`)}</SelectLabel>
              {group.items.map(item => (
                <SelectItem key={item.id} value={item.id}>
                  {ruleText(item.id, item.category).title}
                </SelectItem>
              ))}
            </SelectGroup>
          ))}
          {rule && !ruleKnown && (
            <SelectItem value={rule}>{ruleText(rule).title}</SelectItem>
          )}
        </SelectContent>
      </Select>
    </>
  );

  const filters = (
    <div className="flex flex-wrap items-center gap-x-2 gap-y-1.5">
      <ToggleChips
        single
        aria-label={t('filters.status')}
        value={[status]}
        options={validStatuses.map(value => {
          const count = counts
            ? value === 'all'
              ? counts.open + counts.accepted + counts.ignored + counts.fixed
              : counts[value]
            : undefined;
          return {
            value,
            label: (
              <span className="inline-flex items-center gap-1.5">
                <span>{t(`status.${value}`)}</span>
                {count !== undefined && (
                  <span className="text-xs tabular-nums opacity-75">{formatNumber(count)}</span>
                )}
              </span>
            ),
          };
        })}
        onChange={([next]) => onUpdateParams({ status: next, page: null })}
      />

      <SearchBox
        value={draft}
        onChange={setDraft}
        label={t('filters.search')}
        placeholder={t('filters.search')}
        className="min-w-[170px] flex-1 sm:max-w-[240px] [&_input]:bg-panel"
      />

      <div className="sm:hidden">
        <Popover>
          <PopoverTrigger asChild>
            <Button size="sm" variant={secondaryFilterCount > 0 ? 'primary' : 'secondary'}>
              <SlidersHorizontal size={13} aria-hidden />
              <span>{t('filters.moreFilters')}</span>
              {secondaryFilterCount > 0 && <span className="tabular-nums">{secondaryFilterCount}</span>}
            </Button>
          </PopoverTrigger>
          <PopoverContent align="end" className="flex w-72 flex-col gap-2 p-3">
            {selectControls(false)}
            {hasAnyFilter && (
              <Button size="sm" variant="ghost" onClick={clearFilters}>
                {t('filters.clear')}
              </Button>
            )}
          </PopoverContent>
        </Popover>
      </div>

      <div className="hidden sm:flex sm:flex-wrap sm:items-center sm:gap-1.5">
        {selectControls(true)}
        {hasAnyFilter && (
          <Button size="sm" variant="ghost" onClick={clearFilters}>
            {t('filters.clear')}
          </Button>
        )}
      </div>
    </div>
  );

  return (
    <PinnedPage
      scroll="card"
      fill={total > pageSize}
      header={<>{head}{filters}</>}
      footer={total > pageSize && (
        <Pagination
          page={page}
          pageSize={pageSize}
          total={total}
          onPage={next => onUpdateParams({ page: String(next) })}
        />
      )}
      scrollKey={`findings:${page}`}
    >
      <TabsContent value="findings" className="pt-0">
        {findings.isPending && (
          <div role="status" aria-label={t('common:loading')}><SkeletonRows rows={5} /></div>
        )}
        {findings.isError && !findings.data && (
          <EmptyState
            tone="bad"
            title={t('empty.failed')}
            action={<Button size="sm" onClick={() => void findings.refetch()}>{t('common:retry')}</Button>}
          >
            {findings.error.message}
          </EmptyState>
        )}
        {findings.data && items.length === 0 && (
          <div className="page-enter">
            <EmptyState
              title={isCleanOpen ? t('empty.clean') : t('empty.none')}
              action={hasAnyFilter ? <Button size="sm" onClick={clearFilters}>{t('filters.clear')}</Button> : undefined}
            />
          </div>
        )}
        {items.length > 0 && (
          <div className={cx('motion-fast transition-opacity', findings.isPlaceholderData && 'opacity-60')}>
            <Table className="min-w-[680px]">
              <THead>
                <Tr className="whitespace-nowrap">
                  <Th>{t('columns.level')}</Th>
                  <Th>{t('columns.finding')}</Th>
                  <Th>{t('columns.category')}</Th>
                  <Th>{t('columns.device')}</Th>
                  <Th className="text-right">{t('columns.lastSeen')}</Th>
                  {hasIncidentLinks && <Th className="text-right">{t('columns.incident')}</Th>}
                </Tr>
              </THead>
              <TBody>
                {items.map(item => (
                  <FindingRow
                    key={item.id}
                    finding={item}
                    selected={item.id === findingId}
                    showIncidentColumn={hasIncidentLinks}
                    onOpen={() => onUpdateParams({ finding: String(item.id) }, true)}
                  />
                ))}
              </TBody>
            </Table>
          </div>
        )}
      </TabsContent>
    </PinnedPage>
  );
}
