import { ChevronRight, Lock, Pencil, RotateCcw } from 'lucide-react';
import { useEffect, useId, useMemo, useRef, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { ApiError } from '../../lib/api';
import {
  diffValues,
  issueAt,
  unclaimedIssues,
  useCatalogEntry,
  useCatalogSave,
  validateCatalog,
  type CatalogIssue,
  type FieldChange,
  type SaveResult,
} from '../../lib/catalog';
import { formatNumber } from '../../lib/format';
import { useCanOperate } from '../../lib/session';
import {
  Badge,
  Button,
  IconButton,
  Input,
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
  Spinner,
  Switch,
  TagInput,
  Textarea,
  ToggleChips,
  Tooltip,
} from '../../ui';
import { EntryMenu, IssueList, RestoreDialog, SaveDialog, SourceBadge, useCanEditCatalog, useSavedToast, type FieldSpec } from '../../ui/catalog';
import { cx } from '../../ui/cx';
import { formatUnit } from '../telemetry/common';
import {
  absoluteMinToDisplay,
  buildAnomalyProfileAfter,
  buildAnomalyProfilePatch,
  buildAnomalyRuleAfter,
  buildAnomalyRulePatch,
  fractionToPercent,
  initialProfileForm,
  initialRuleForm,
  profileAbsoluteMinUnit,
  ruleFieldOverrides,
  validateProfileForm,
  validateRuleForm,
  type AbsoluteMinSuffix,
  type AnomalyProfileDoc,
  type AnomalyRuleDoc,
  withProfileDefaults,
  type FieldErrorSpec,
  type ProfileEditForm,
  type RuleEditForm,
} from './anomalyEdit';
import { anomalyProfilesDir, anomalyRulesDir, useRulesRefresh, type AnomalyInfo, type SeverityLevel } from './api';

/** Formats a [0, 1] coverage ratio as a percentage string without the `%` suffix. */
export function formatCoveragePercent(ratio: number): string {
  return formatNumber(Math.round(ratio * 1000) / 10, { maximumFractionDigits: 1 });
}

type EditScope = 'rule' | 'profile';

const missing = <span className="text-dim">—</span>;
const fallbackSeverities: SeverityLevel[] = ['critical', 'error', 'warning', 'info'].map(value => ({ value, incident_severity: '' }));
const validLabelRe = /^[a-zA-Z_][a-zA-Z0-9_]*$/;

function isValidSignalLabel(word: string): boolean {
  return validLabelRe.test(word) && word !== '__name__' && word !== 'severity' && word !== 'alertname' && !word.startsWith('picus_');
}

function useAnomalyRuleFields(unit: string): FieldSpec[] {
  const { t } = useTranslation(['alertrules', 'catalog']);
  return useMemo(() => [
    { path: 'name', hidden: true },
    { path: 'enabled', label: t('detail.enabled'), format: v => t(v === false ? 'fields.off' : 'fields.on') },
    { path: 'mode', label: t('noise.title'), format: v => t(v === 'shadow' ? 'noise.shadow' : 'noise.goLive') },
    { path: 'severity', label: t('anomaly.edit.severity') },
    { path: 'weekly', label: t('anomaly.field.weekly'), format: v => (v ? t('anomaly.edit.weeklyOn') : t('anomaly.field.weeklyOff')) },
    { path: 'detect.for', label: t('anomaly.field.for') },
    { path: 'detect.ratio', label: t('anomaly.field.ratio'), format: v => `${v}×` },
    {
      path: 'detect.absolute_min',
      label: t('anomaly.field.absoluteMin'),
      format: v => (typeof v === 'number' ? formatUnit(v, unit) : String(v ?? '')),
    },
    {
      path: 'detect.new_normal_after',
      label: t('anomaly.field.newNormal'),
      format: v => (!v || v === '0s' ? t('anomaly.field.newNormalOff') : String(v)),
    },
    { path: 'growth.window', label: t('anomaly.edit.growthWindow') },
    { path: 'growth.start_window', label: t('anomaly.edit.growthStartWindow') },
    {
      path: 'growth.min_rise_ratio',
      label: t('anomaly.edit.growthMinRise'),
      format: v => (typeof v === 'number' ? `${fractionToPercent(v)}%` : String(v ?? '')),
    },
    { path: 'growth.day_window', label: t('anomaly.edit.growthDayWindow') },
    { path: 'signal.expr', label: t('anomaly.edit.signalExpr') },
    { path: 'signal.by', label: t('anomaly.edit.signalBy') },
    { path: 'volume.expr', label: t('anomaly.edit.volumeExpr') },
    { path: 'volume.min', label: t('anomaly.edit.volumeMin') },
  ], [t, unit]);
}

function useAnomalyProfileFields(category: string): FieldSpec[] {
  const { t } = useTranslation(['alertrules', 'catalog']);
  const unit = profileAbsoluteMinUnit(category);
  return useMemo(() => [
    { path: 'category', hidden: true },
    { path: 'severity', label: t('anomaly.edit.severity') },
    { path: 'baseline.window', label: t('anomaly.edit.baselineWindow') },
    { path: 'baseline.quantile', label: t('anomaly.edit.baselineQuantile') },
    { path: 'baseline.exclude_recent', label: t('anomaly.edit.excludeRecent') },
    {
      path: 'baseline.min_coverage',
      label: t('anomaly.field.coverage'),
      format: v => (typeof v === 'number' ? `${fractionToPercent(v)}%` : String(v ?? '')),
    },
    { path: 'seasonal.weekly', label: t('anomaly.field.weekly'), format: v => (v ? t('anomaly.edit.weeklyOn') : t('anomaly.field.weeklyOff')) },
    { path: 'seasonal.window', label: t('anomaly.edit.weeklyWindow') },
    { path: 'detect.for', label: t('anomaly.field.for') },
    { path: 'detect.ratio', label: t('anomaly.field.ratio'), format: v => `${v}×` },
    {
      path: 'detect.absolute_min',
      label: t('anomaly.field.absoluteMin'),
      format: v => (typeof v === 'number' ? (unit ? formatUnit(v, unit) : String(v)) : t('catalog:value.none')),
    },
    {
      path: 'detect.new_normal_after',
      label: t('anomaly.field.newNormal'),
      format: v => (!v || v === '0s' ? t('anomaly.field.newNormalOff') : String(v)),
    },
    { path: 'growth.window', label: t('anomaly.edit.growthWindow') },
    { path: 'growth.start_window', label: t('anomaly.edit.growthStartWindow') },
    {
      path: 'growth.min_rise_ratio',
      label: t('anomaly.edit.growthMinRise'),
      format: v => (typeof v === 'number' ? `${fractionToPercent(v)}%` : String(v ?? '')),
    },
    { path: 'growth.day_window', label: t('anomaly.edit.growthDayWindow') },
  ], [t, unit]);
}

function FormRow({ label, overriddenHint, error, reset, children }: {
  label: string;
  overriddenHint?: string;
  error?: string;
  reset?: ReactNode;
  children: ReactNode;
}) {
  return (
    <>
      <dt className="flex items-center gap-1.5 pt-1.5 text-dim">
        <span>{label}</span>
        {overriddenHint && (
          <Tooltip content={overriddenHint}>
            <span className="size-1.5 shrink-0 rounded-full bg-accent-fg" aria-hidden />
          </Tooltip>
        )}
      </dt>
      <dd className="m-0 flex min-w-0 flex-col gap-1">
        <div className="flex min-w-0 items-center gap-1.5">
          <div className="min-w-0 flex-1">{children}</div>
          {reset}
        </div>
        {error && <p role="alert" className="ui-reveal m-0 text-xs leading-4 text-bad">{error}</p>}
      </dd>
    </>
  );
}

/** Parameter card for an anomaly detection rule: read-only summary with in-place rule & category editing for operators/admins. */
export function AnomalyParamsCard({
  anomaly,
  duration,
  severity,
  severities,
  canEdit,
  categoryRuleCount,
}: {
  anomaly: AnomalyInfo;
  duration: string;
  severity: string;
  severities: SeverityLevel[];
  canEdit: boolean;
  categoryRuleCount: number;
}) {
  const { t } = useTranslation(['alertrules', 'catalog']);
  const refresh = useRulesRefresh();
  const savedToast = useSavedToast();
  const isOperatorOrAdmin = useCanOperate();
  const canEditRuleCatalog = useCanEditCatalog(anomalyRulesDir);
  const canEditProfileCatalog = useCanEditCatalog(anomalyProfilesDir);
  const canEditRule = canEdit && isOperatorOrAdmin && canEditRuleCatalog;
  const canEditProfile = canEdit && isOperatorOrAdmin && canEditProfileCatalog;

  const isGrowth = !!anomaly.growth || anomaly.category === 'growth';
  const method = isGrowth ? 'growth' : anomaly.weekly ? 'weekly' : 'baseline';
  const recordEntries = Object.entries(anomaly.records ?? {});
  const severityOptions = severities.length > 0 ? severities : fallbackSeverities;

  const ruleEntry = useCatalogEntry<AnomalyRuleDoc>(anomalyRulesDir, canEditRule ? anomaly.rule : null);
  const profileEntry = useCatalogEntry<AnomalyProfileDoc>(anomalyProfilesDir, canEditRule ? anomaly.category : null);

  const [editing, setEditing] = useState(false);
  const [scope, setScope] = useState<EditScope>('rule');
  const [advancedOpen, setAdvancedOpen] = useState(false);
  const [ruleForm, setRuleForm] = useState<RuleEditForm>(() =>
    initialRuleForm(ruleEntry.data, profileEntry.data?.effective, anomaly, duration, severity),
  );
  const [profileForm, setProfileForm] = useState<ProfileEditForm>(() =>
    initialProfileForm(profileEntry.data, anomaly),
  );
  const [liveIssues, setLiveIssues] = useState<CatalogIssue[]>([]);
  const [livePending, setLivePending] = useState(false);
  const [confirm, setConfirm] = useState<{ key: string; value: unknown; base_version: number; changes: FieldChange[] } | null>(null);
  const [restoring, setRestoring] = useState(false);
  const [conflictError, setConflictError] = useState<string | null>(null);
  const [submitError, setSubmitError] = useState<string | null>(null);

  const sectionRef = useRef<HTMLElement>(null);
  const weeklySwitchId = useId();
  const profileWeeklySwitchId = useId();
  const prevVersionsRef = useRef<{ rule?: number; profile?: number }>({});

  // Refresh the alert rules list when catalog entries change externally (e.g. via EntryMenu restore/rollback).
  useEffect(() => {
    const rv = ruleEntry.data?.version;
    const pv = profileEntry.data?.version;
    const prev = prevVersionsRef.current;
    if ((prev.rule !== undefined && rv !== undefined && prev.rule !== rv) ||
        (prev.profile !== undefined && pv !== undefined && prev.profile !== pv)) {
      refresh();
    }
    prevVersionsRef.current = { rule: rv, profile: pv };
  }, [ruleEntry.data?.version, profileEntry.data?.version, refresh]);

  // Reset edit mode when switching to a different rule.
  useEffect(() => {
    setEditing(false);
    setScope('rule');
    setAdvancedOpen(false);
    setConfirm(null);
    setRestoring(false);
    setConflictError(null);
    setSubmitError(null);
    setLiveIssues([]);
  }, [anomaly.rule]);

  const ruleFields = useAnomalyRuleFields(anomaly.unit);
  const profileFields = useAnomalyProfileFields(anomaly.category);

  const activeDir = scope === 'rule' ? anomalyRulesDir : anomalyProfilesDir;
  const activeEntry = scope === 'rule' ? ruleEntry : profileEntry;
  const activeFields = scope === 'rule' ? ruleFields : profileFields;

  const onSaved = (result: SaveResult) => {
    setConfirm(null);
    setConflictError(null);
    setSubmitError(null);
    setLiveIssues([]);
    savedToast(result);
    refresh();
    setEditing(false);
  };

  const ruleSave = useCatalogSave(anomalyRulesDir, onSaved);
  const profileSave = useCatalogSave(anomalyProfilesDir, onSaved);
  const activeSave = scope === 'rule' ? ruleSave : profileSave;

  const touch = () => {
    if (activeSave.isError) activeSave.reset();
    if (conflictError) setConflictError(null);
    if (submitError) setSubmitError(null);
  };

  const resetForms = () => {
    setRuleForm(initialRuleForm(ruleEntry.data, profileEntry.data?.effective, anomaly, duration, severity));
    setProfileForm(initialProfileForm(profileEntry.data, anomaly));
    setLiveIssues([]);
    setConflictError(null);
    setSubmitError(null);
    ruleSave.reset();
    profileSave.reset();
  };

  const startEdit = () => {
    resetForms();
    setScope('rule');
    setAdvancedOpen(false);
    setEditing(true);
  };

  const cancelEdit = () => {
    resetForms();
    setEditing(false);
  };

  // Escape cancels in-place edit when focus is inside the card and no confirmation dialog is open.
  useEffect(() => {
    if (!editing || confirm !== null || restoring) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key !== 'Escape') return;
      if (!sectionRef.current?.contains(document.activeElement)) return;
      event.preventDefault();
      event.stopPropagation();
      cancelEdit();
    };
    window.addEventListener('keydown', onKeyDown, true);
    return () => window.removeEventListener('keydown', onKeyDown, true);
    // cancelEdit closes over current resetForms; rebinding on editing/modal state is sufficient.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [editing, confirm, restoring]);

  const profileEffective = profileEntry.data?.effective ?? null;
  const hasBelowVolume = !!ruleEntry.data?.below_value?.volume;

  const clientErrors = useMemo<Record<string, FieldErrorSpec>>(() => {
    if (!editing) return {};
    return scope === 'rule'
      ? validateRuleForm(ruleForm, profileEffective, isGrowth, hasBelowVolume)
      : validateProfileForm(profileForm, isGrowth);
  }, [editing, scope, ruleForm, profileForm, profileEffective, isGrowth, hasBelowVolume]);

  const hasClientError = Object.keys(clientErrors).length > 0;

  const initialRulePatch = useMemo(() => {
    if (!ruleEntry.data) return undefined;
    return buildAnomalyRulePatch({
      entry: ruleEntry.data,
      profile: profileEffective,
      form: initialRuleForm(ruleEntry.data, profileEffective, anomaly, duration, severity),
      isGrowth,
    });
  }, [ruleEntry.data, profileEffective, anomaly, duration, severity, isGrowth]);

  const rulePatch = useMemo(() => {
    if (!ruleEntry.data) return undefined;
    return buildAnomalyRulePatch({
      entry: ruleEntry.data,
      profile: profileEffective,
      form: ruleForm,
      isGrowth,
    });
  }, [ruleEntry.data, profileEffective, ruleForm, isGrowth]);

  const initialProfilePatch = useMemo(() => {
    if (!profileEntry.data) return undefined;
    return buildAnomalyProfilePatch({
      entry: profileEntry.data,
      form: initialProfileForm(profileEntry.data, anomaly),
      isGrowth,
    });
  }, [profileEntry.data, anomaly, isGrowth]);

  const profilePatch = useMemo(() => {
    if (!profileEntry.data) return undefined;
    return buildAnomalyProfilePatch({
      entry: profileEntry.data,
      form: profileForm,
      isGrowth,
    });
  }, [profileEntry.data, profileForm, isGrowth]);

  const currentPatch = scope === 'rule' ? rulePatch : profilePatch;
  const initialPatch = scope === 'rule' ? initialRulePatch : initialProfilePatch;
  const dirty = editing && !!activeEntry.data && JSON.stringify(currentPatch) !== JSON.stringify(initialPatch);

  // Live server validation via validateCatalog (debounced, matching DialectEditor).
  const patchJson = currentPatch ? JSON.stringify(currentPatch) : '';
  const activeKey = activeEntry.data?.key ?? '';
  useEffect(() => {
    if (!editing || !dirty || !patchJson || hasClientError || !activeKey) {
      setLiveIssues([]);
      setLivePending(false);
      return;
    }
    let active = true;
    setLivePending(true);
    const timer = setTimeout(() => {
      validateCatalog(activeDir, { key: activeKey, value: JSON.parse(patchJson) }).then(
        res => {
          if (active) {
            setLiveIssues(res.errors);
            setLivePending(false);
          }
        },
        () => {
          if (active) setLivePending(false);
        },
      );
    }, 350);
    return () => {
      active = false;
      clearTimeout(timer);
    };
  }, [editing, dirty, patchJson, hasClientError, activeDir, activeKey]);

  const issues = activeSave.issues.length ? activeSave.issues : liveIssues;
  const fieldError = (path: string): string | undefined => {
    const serverMsg = issueAt(issues, path);
    if (serverMsg) return serverMsg;
    const spec = clientErrors[path];
    return spec ? t(`anomaly.edit.err.${spec.key}`, spec.params ?? {}) : undefined;
  };

  const claimedPaths = useMemo(() => {
    if (scope === 'rule') {
      return isGrowth
        ? ['detect.for', 'detect.ratio', 'detect.absolute_min', 'severity', 'growth.window', 'growth.start_window', 'growth.min_rise_ratio', 'growth.day_window', 'signal.expr', 'signal.by', 'volume.expr', 'volume.min']
        : ['detect.for', 'detect.ratio', 'detect.absolute_min', 'detect.new_normal_after', 'weekly', 'severity', 'signal.expr', 'signal.by', 'volume.expr', 'volume.min'];
    }
    return isGrowth
      ? ['baseline.window', 'baseline.quantile', 'baseline.exclude_recent', 'baseline.min_coverage', 'detect.for', 'detect.ratio', 'detect.absolute_min', 'severity', 'growth.window', 'growth.start_window', 'growth.min_rise_ratio', 'growth.day_window']
      : ['baseline.window', 'baseline.quantile', 'baseline.exclude_recent', 'baseline.min_coverage', 'seasonal.weekly', 'seasonal.window', 'detect.for', 'detect.ratio', 'detect.absolute_min', 'detect.new_normal_after', 'severity'];
  }, [scope, isGrowth]);

  const overrides = useMemo(
    () => (editing && scope === 'rule' ? ruleFieldOverrides(ruleForm, profileEffective, isGrowth) : {}),
    [editing, scope, ruleForm, profileEffective, isGrowth],
  );

  const updateRule = (patch: Partial<RuleEditForm>) => {
    setRuleForm(prev => ({ ...prev, ...patch }));
    touch();
  };

  const updateProfile = (patch: Partial<ProfileEditForm>) => {
    setProfileForm(prev => ({ ...prev, ...patch }));
    touch();
  };

  const resetRuleField = (path: string) => {
    if (!profileEffective) return;
    switch (path) {
      case 'detect.for':
        if (profileEffective.detect?.for) updateRule({ for: profileEffective.detect.for });
        break;
      case 'detect.ratio':
        if (profileEffective.detect?.ratio != null) updateRule({ ratio: String(profileEffective.detect.ratio) });
        break;
      case 'detect.absolute_min':
        if (profileEffective.detect?.absolute_min != null) {
          const disp = absoluteMinToDisplay(profileEffective.detect.absolute_min, anomaly.unit);
          updateRule({ absoluteMin: String(disp.value), absoluteMinUnit: disp.unit });
        }
        break;
      case 'detect.new_normal_after': {
        const nn = profileEffective.detect?.new_normal_after;
        updateRule({ newNormalAfter: !nn || nn === '0s' ? '' : nn });
        break;
      }
      case 'weekly':
        if (profileEffective.seasonal?.weekly !== undefined) updateRule({ weekly: profileEffective.seasonal.weekly });
        break;
      case 'severity':
        if (profileEffective.severity) updateRule({ severity: profileEffective.severity });
        break;
      case 'growth.window':
        if (profileEffective.growth?.window) updateRule({ growthWindow: profileEffective.growth.window });
        break;
      case 'growth.start_window':
        if (profileEffective.growth?.start_window) updateRule({ growthStartWindow: profileEffective.growth.start_window });
        break;
      case 'growth.min_rise_ratio':
        if (profileEffective.growth?.min_rise_ratio != null) {
          updateRule({ growthMinRisePercent: String(fractionToPercent(profileEffective.growth.min_rise_ratio)) });
        }
        break;
      case 'growth.day_window':
        if (profileEffective.growth?.day_window) updateRule({ growthDayWindow: profileEffective.growth.day_window });
        break;
    }
  };

  const resetButton = (path: string) => {
    if (!overrides[path]) return null;
    return (
      <IconButton label={t('anomaly.edit.resetField')} onClick={() => resetRuleField(path)}>
        <RotateCcw size={13} aria-hidden />
      </IconButton>
    );
  };

  const ruleUnitOptions: AbsoluteMinSuffix[] = anomaly.unit === 'bytes' ? ['MiB', 'GiB'] : anomaly.unit === 'seconds' ? ['ms', 's'] : [];
  const profileUnit = profileAbsoluteMinUnit(anomaly.category);
  const profileUnitOptions: AbsoluteMinSuffix[] = profileUnit === 'seconds' ? ['ms', 's'] : [];

  const handleSaveClick = () => {
    if (!activeEntry.data) return;
    if (currentPatch === null) {
      if (activeEntry.data.layers.ui) setRestoring(true);
      return;
    }
    const after = scope === 'rule'
      ? buildAnomalyRuleAfter({ entry: ruleEntry.data!, profile: profileEffective, form: ruleForm, isGrowth })
      : buildAnomalyProfileAfter({ entry: profileEntry.data!, form: profileForm, isGrowth });
    setConfirm({
      key: activeEntry.data.key,
      value: currentPatch,
      base_version: activeEntry.data.version,
      changes: scope === 'rule'
        ? diffValues(withProfileDefaults(ruleEntry.data!.effective, profileEffective), withProfileDefaults(after as AnomalyRuleDoc, profileEffective))
        : diffValues(activeEntry.data.effective, after),
    });
  };

  const handleConfirmSave = (note: string) => {
    if (!confirm) return;
    activeSave.mutate(
      { key: confirm.key, value: confirm.value, note, base_version: confirm.base_version },
      {
        onError: error => {
          setConfirm(null);
          if (error instanceof ApiError && error.code === 'catalog.conflict') {
            setConflictError(error.message);
          } else if (!(error instanceof ApiError && error.code === 'catalog.invalid')) {
            setSubmitError(error.message);
          }
        },
      },
    );
  };

  const handleReloadAfterConflict = async () => {
    setConflictError(null);
    setSubmitError(null);
    ruleSave.reset();
    profileSave.reset();
    const [freshRule, freshProfile] = await Promise.all([ruleEntry.refetch(), profileEntry.refetch()]);
    setRuleForm(initialRuleForm(freshRule.data, freshProfile.data?.effective, anomaly, duration, severity));
    setProfileForm(initialProfileForm(freshProfile.data, anomaly));
    setLiveIssues([]);
    refresh();
  };

  const categoryLabel = t(`anomaly.category.${anomaly.category}`, { defaultValue: anomaly.category });
  const hasAdvancedError = ['signal.expr', 'signal.by', 'volume.expr', 'volume.min'].some(p => !!fieldError(p));
  const saveDisabled = !dirty || hasClientError || issues.length > 0 || livePending || activeSave.isPending || !activeEntry.data;
  const entryTitle = scope === 'rule' ? (anomaly.title || anomaly.rule) : categoryLabel;

  const renderAbsoluteMinInput = (
    val: string,
    unitVal: AbsoluteMinSuffix,
    options: AbsoluteMinSuffix[],
    placeholder: string | undefined,
    onChangeVal: (v: string) => void,
    onChangeUnit: (u: AbsoluteMinSuffix) => void,
    reset?: ReactNode,
  ) => (
    <FormRow label={t('anomaly.field.absoluteMin')} overriddenHint={reset ? t('anomaly.edit.overriddenHint') : undefined} error={fieldError('detect.absolute_min')} reset={reset}>
      <div className="flex items-center gap-1.5">
        <Input
          inputMode="decimal"
          value={val}
          placeholder={placeholder}
          aria-label={t('anomaly.field.absoluteMin')}
          aria-invalid={fieldError('detect.absolute_min') ? true : undefined}
          className="min-w-0 flex-1 font-mono text-xs tabular-nums"
          onChange={e => onChangeVal(e.target.value)}
        />
        {options.length > 0 && (
          <Select value={unitVal} onValueChange={v => onChangeUnit(v as AbsoluteMinSuffix)}>
            <SelectTrigger aria-label={t('anomaly.field.unit')} className="w-20! shrink-0 font-mono text-xs">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {options.map(u => (
                <SelectItem key={u} value={u} className="font-mono text-xs">{u}</SelectItem>
              ))}
            </SelectContent>
          </Select>
        )}
      </div>
    </FormRow>
  );

  const renderSeveritySelect = (val: string, onChange: (v: string) => void, reset?: ReactNode) => (
    <FormRow label={t('anomaly.edit.severity')} overriddenHint={reset ? t('anomaly.edit.overriddenHint') : undefined} error={fieldError('severity')} reset={reset}>
      <Select value={val} onValueChange={onChange}>
        <SelectTrigger aria-label={t('anomaly.edit.severity')} className="text-xs">
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          {severityOptions.map(level => {
            const label = t(`severity.${level.value}`, { defaultValue: level.value });
            return (
              <SelectItem key={level.value} value={level.value} className="text-xs">
                {level.incident_severity ? `${level.incident_severity} · ${label}` : label}
              </SelectItem>
            );
          })}
        </SelectContent>
      </Select>
    </FormRow>
  );

  return (
    <section
      ref={sectionRef}
      aria-label={t('anomaly.params')}
      aria-readonly={canEditRule ? undefined : 'true'}
      className="flex flex-col gap-3 rounded-[10px] border border-line bg-bg/50 p-3.5"
    >
      <header className="flex items-center gap-2">
        <h3 className="m-0 shrink-0 text-[13px] font-semibold text-fg">{t('anomaly.params')}</h3>
        {/* A long method line wraps in its own box, so the actions stay on the title's row. */}
        <span className="min-w-0 flex-1 text-xs text-muted">
          {t(`anomaly.method.${method}`)}
        </span>
        <span className="flex shrink-0 items-center gap-1.5">
          {canEditRule ? (
            <>
              {!editing && (
                <Button size="sm" onClick={startEdit}>
                  <Pencil size={13} aria-hidden />
                  {t('actions.edit')}
                </Button>
              )}
              {editing && scope === 'rule' && ruleEntry.data && (
                <EntryMenu dir={anomalyRulesDir} entry={ruleEntry.data} title={entryTitle} fields={ruleFields} />
              )}
              {editing && scope !== 'rule' && profileEntry.data && (
                <EntryMenu dir={anomalyProfilesDir} entry={profileEntry.data} title={entryTitle} fields={profileFields} />
              )}
              {!editing && ruleEntry.data && (
                <EntryMenu dir={anomalyRulesDir} entry={ruleEntry.data} title={anomaly.title || anomaly.rule} fields={ruleFields} />
              )}
            </>
          ) : (
            <Tooltip content={t('anomaly.readonly')}>
              <span tabIndex={0} className="inline-flex rounded">
                <Badge tone="neutral">
                  <span className="inline-flex items-center gap-1">
                    <Lock size={11} aria-hidden />
                    {t('readonly.label')}
                  </span>
                </Badge>
              </span>
            </Tooltip>
          )}
        </span>
      </header>

      {!editing ? (
        <>
          <div className="flex flex-col gap-1">
            <span className="text-xs text-dim">{t('anomaly.field.signal')}</span>
            <pre className="m-0 max-h-28 overflow-auto whitespace-pre-wrap break-all rounded-md bg-code-bg px-2.5 py-2 font-mono text-xs leading-5 text-code-fg">
              {anomaly.signal}
            </pre>
          </div>

          <dl className="m-0 grid grid-cols-[minmax(84px,max-content)_minmax(0,1fr)] gap-x-4 gap-y-2 text-[13px] leading-5">
            <dt className="text-dim">{t('anomaly.field.by')}</dt>
            <dd className="m-0 flex min-w-0 flex-wrap gap-1">
              {anomaly.by.length > 0
                ? anomaly.by.map(label => (
                  <span key={label} className="rounded bg-panel-2 px-1.5 py-0.5 font-mono text-xs text-fg">
                    {label}
                  </span>
                ))
                : missing}
            </dd>

            <dt className="text-dim">{t('anomaly.field.unit')}</dt>
            <dd className="m-0 font-mono text-xs text-fg">{anomaly.unit || '—'}</dd>

            {anomaly.growth ? (
              <>
                <dt className="text-dim">{t('anomaly.field.growthWindow')}</dt>
                <dd className="m-0 text-fg">
                  {t('anomaly.field.growthWindowValue', { window: anomaly.growth.window, start: anomaly.growth.start_window })}
                </dd>

                <dt className="text-dim">{t('anomaly.field.rise')}</dt>
                <dd className="m-0 text-fg">
                  {t('anomaly.field.riseValue', {
                    percent: formatNumber(anomaly.growth.min_rise_ratio * 100, { maximumFractionDigits: 1 }),
                    min: formatUnit(anomaly.absolute_min, anomaly.unit),
                  })}
                </dd>

                <dt className="text-dim">{t('anomaly.field.yesterday')}</dt>
                <dd className="m-0 text-fg">
                  {t('anomaly.field.yesterdayValue', {
                    ratio: formatNumber(anomaly.ratio, { maximumFractionDigits: 4 }),
                    window: anomaly.growth.day_window,
                  })}
                </dd>

                <dt className="text-dim">{t('anomaly.field.recovery')}</dt>
                <dd className="m-0 text-fg">
                  {t('anomaly.field.recoveryValue', {
                    window: anomaly.baseline_window,
                    quantile: formatNumber(anomaly.quantile, { maximumFractionDigits: 4 }),
                    exclude: anomaly.exclude_recent,
                  })}
                </dd>
              </>
            ) : (
              <>
                <dt className="text-dim">{t('anomaly.field.baseline')}</dt>
                <dd className="m-0 text-fg">
                  {t('anomaly.field.baselineValue', {
                    window: anomaly.baseline_window,
                    quantile: formatNumber(anomaly.quantile, { maximumFractionDigits: 4 }),
                    exclude: anomaly.exclude_recent,
                  })}
                </dd>

                <dt className="text-dim">{t('anomaly.field.weekly')}</dt>
                <dd className={anomaly.weekly ? 'm-0 text-fg' : 'm-0 text-dim'}>
                  {anomaly.weekly
                    ? t('anomaly.field.weeklyValue', { window: anomaly.weekly_window || '—' })
                    : t('anomaly.field.weeklyOff')}
                </dd>

                <dt className="text-dim">{t('anomaly.field.ratio')}</dt>
                <dd className="m-0 text-fg">
                  {t('anomaly.field.ratioValue', { ratio: formatNumber(anomaly.ratio, { maximumFractionDigits: 4 }) })}
                </dd>

                <dt className="text-dim">{t('anomaly.field.absoluteMin')}</dt>
                <dd className="m-0 font-mono text-xs tabular-nums text-fg">
                  {formatUnit(anomaly.absolute_min, anomaly.unit)}
                </dd>
              </>
            )}

            <dt className="text-dim">{t('anomaly.field.volumeMin')}</dt>
            <dd className={anomaly.volume_min != null ? 'm-0 text-fg' : 'm-0 text-dim'}>
              {anomaly.volume_min != null
                ? t('anomaly.field.volumeMinValue', { value: formatNumber(anomaly.volume_min, { maximumFractionDigits: 4 }) })
                : t('anomaly.field.volumeNone')}
            </dd>

            <dt className="text-dim">{t('anomaly.field.for')}</dt>
            <dd className="m-0 font-mono text-xs tabular-nums text-fg">{duration || t('forNow')}</dd>

            <dt className="text-dim">{t('anomaly.field.coverage')}</dt>
            <dd className="m-0 text-fg">
              {t('anomaly.field.coverageValue', { percent: formatCoveragePercent(anomaly.min_coverage) })}
            </dd>

            {!anomaly.growth && (
              <>
                <dt className="text-dim">{t('anomaly.field.newNormal')}</dt>
                <dd className={anomaly.new_normal_after ? 'm-0 text-fg' : 'm-0 text-dim'}>
                  {anomaly.new_normal_after
                    ? t('anomaly.field.newNormalValue', { duration: anomaly.new_normal_after })
                    : t('anomaly.field.newNormalOff')}
                </dd>
              </>
            )}

            {recordEntries.length > 0 && (
              <>
                <dt className="text-dim">{t('anomaly.field.records')}</dt>
                <dd className="m-0 flex min-w-0 flex-col gap-1">
                  {recordEntries.map(([part, recordName]) => (
                    <div key={part} className="flex min-w-0 items-baseline gap-2 font-mono text-xs">
                      <span className="shrink-0 text-dim">{part}</span>
                      <Tooltip content={recordName}>
                        <span className="min-w-0 truncate text-muted">{recordName}</span>
                      </Tooltip>
                    </div>
                  ))}
                </dd>
              </>
            )}
          </dl>

          {!canEditRule && (
            <footer className="flex flex-wrap items-center justify-between gap-2 border-t border-panel-2 pt-2.5">
              <span className="text-xs text-dim">{t('anomaly.readonly')}</span>
              <span className="text-xs text-dim">
                {t('anomaly.editInCatalog')} <code className="font-mono">catalog.d/anomaly-rules/{anomaly.rule}</code>
              </span>
            </footer>
          )}
        </>
      ) : (
        <div className="ui-reveal flex flex-col gap-3">
          <div className="flex flex-col gap-1.5">
            <ToggleChips
              single
              aria-label={t('anomaly.edit.scope')}
              value={[scope]}
              onChange={([next]) => {
                if (next === 'profile' && !canEditProfile) return;
                setScope(next);
                setLiveIssues([]);
                setConflictError(null);
                setSubmitError(null);
                ruleSave.reset();
                profileSave.reset();
              }}
              options={[
                { value: 'rule', label: t('anomaly.edit.scopeRule') },
                { value: 'profile', label: t('anomaly.edit.scopeCategory') },
              ]}
            />
            {scope === 'profile' && (
              <p className="ui-reveal m-0 text-xs text-muted">
                {t('anomaly.edit.categoryImpact', { category: categoryLabel, count: categoryRuleCount })}
              </p>
            )}
          </div>

          {activeEntry.isPending ? (
            <div className="flex flex-col gap-2 py-1" role="status" aria-label={t('anomaly.params')}>
              {[0, 1, 2, 3].map(i => <div key={i} className="ui-skeleton h-8 rounded-lg" />)}
            </div>
          ) : activeEntry.isError || !activeEntry.data ? (
            <div role="alert" className="flex items-center justify-between gap-2 rounded-lg border border-bad-line bg-bad-soft px-3 py-2 text-xs text-bad-text">
              <span>{activeEntry.error?.message || t('anomaly.edit.loadError')}</span>
              <Button size="sm" onClick={() => void activeEntry.refetch()}>{t('retry')}</Button>
            </div>
          ) : scope === 'rule' ? (
            <>
              <dl className="m-0 grid grid-cols-[minmax(84px,max-content)_minmax(0,1fr)] items-start gap-x-4 gap-y-2.5 text-[13px] leading-5">
                <FormRow label={t('anomaly.field.for')} overriddenHint={overrides['detect.for'] ? t('anomaly.edit.overriddenHint') : undefined} error={fieldError('detect.for')} reset={resetButton('detect.for')}>
                  <Input
                    value={ruleForm.for}
                    placeholder={t('anomaly.edit.durationPlaceholder')}
                    aria-label={t('anomaly.field.for')}
                    aria-invalid={fieldError('detect.for') ? true : undefined}
                    spellCheck={false}
                    className="font-mono text-xs tabular-nums"
                    onChange={e => updateRule({ for: e.target.value })}
                  />
                </FormRow>

                <FormRow label={t('anomaly.field.ratio')} overriddenHint={overrides['detect.ratio'] ? t('anomaly.edit.overriddenHint') : undefined} error={fieldError('detect.ratio')} reset={resetButton('detect.ratio')}>
                  <div className="flex items-center gap-1.5">
                    <Input
                      inputMode="decimal"
                      value={ruleForm.ratio}
                      aria-label={t('anomaly.field.ratio')}
                      aria-invalid={fieldError('detect.ratio') ? true : undefined}
                      className="min-w-0 flex-1 font-mono text-xs tabular-nums"
                      onChange={e => updateRule({ ratio: e.target.value })}
                    />
                    <span className="text-xs text-dim" aria-hidden>×</span>
                  </div>
                </FormRow>

                {renderAbsoluteMinInput(
                  ruleForm.absoluteMin,
                  ruleForm.absoluteMinUnit,
                  ruleUnitOptions,
                  undefined,
                  v => updateRule({ absoluteMin: v }),
                  u => updateRule({ absoluteMinUnit: u }),
                  resetButton('detect.absolute_min'),
                )}

                {isGrowth ? (
                  <>
                    <FormRow label={t('anomaly.edit.growthWindow')} overriddenHint={overrides['growth.window'] ? t('anomaly.edit.overriddenHint') : undefined} error={fieldError('growth.window')} reset={resetButton('growth.window')}>
                      <Input
                        value={ruleForm.growthWindow}
                        placeholder={t('anomaly.edit.durationPlaceholder')}
                        aria-label={t('anomaly.edit.growthWindow')}
                        aria-invalid={fieldError('growth.window') ? true : undefined}
                        spellCheck={false}
                        className="font-mono text-xs tabular-nums"
                        onChange={e => updateRule({ growthWindow: e.target.value })}
                      />
                    </FormRow>

                    <FormRow label={t('anomaly.edit.growthStartWindow')} overriddenHint={overrides['growth.start_window'] ? t('anomaly.edit.overriddenHint') : undefined} error={fieldError('growth.start_window')} reset={resetButton('growth.start_window')}>
                      <Input
                        value={ruleForm.growthStartWindow}
                        placeholder={t('anomaly.edit.durationPlaceholder')}
                        aria-label={t('anomaly.edit.growthStartWindow')}
                        aria-invalid={fieldError('growth.start_window') ? true : undefined}
                        spellCheck={false}
                        className="font-mono text-xs tabular-nums"
                        onChange={e => updateRule({ growthStartWindow: e.target.value })}
                      />
                    </FormRow>

                    <FormRow label={t('anomaly.edit.growthMinRise')} overriddenHint={overrides['growth.min_rise_ratio'] ? t('anomaly.edit.overriddenHint') : undefined} error={fieldError('growth.min_rise_ratio')} reset={resetButton('growth.min_rise_ratio')}>
                      <div className="flex items-center gap-1.5">
                        <Input
                          inputMode="decimal"
                          value={ruleForm.growthMinRisePercent}
                          aria-label={t('anomaly.edit.growthMinRise')}
                          aria-invalid={fieldError('growth.min_rise_ratio') ? true : undefined}
                          className="min-w-0 flex-1 font-mono text-xs tabular-nums"
                          onChange={e => updateRule({ growthMinRisePercent: e.target.value })}
                        />
                        <span className="text-xs text-dim" aria-hidden>%</span>
                      </div>
                    </FormRow>

                    <FormRow label={t('anomaly.edit.growthDayWindow')} overriddenHint={overrides['growth.day_window'] ? t('anomaly.edit.overriddenHint') : undefined} error={fieldError('growth.day_window')} reset={resetButton('growth.day_window')}>
                      <Input
                        value={ruleForm.growthDayWindow}
                        placeholder={t('anomaly.edit.durationPlaceholder')}
                        aria-label={t('anomaly.edit.growthDayWindow')}
                        aria-invalid={fieldError('growth.day_window') ? true : undefined}
                        spellCheck={false}
                        className="font-mono text-xs tabular-nums"
                        onChange={e => updateRule({ growthDayWindow: e.target.value })}
                      />
                    </FormRow>
                  </>
                ) : (
                  <>
                    <FormRow label={t('anomaly.field.newNormal')} overriddenHint={overrides['detect.new_normal_after'] ? t('anomaly.edit.overriddenHint') : undefined} error={fieldError('detect.new_normal_after')} reset={resetButton('detect.new_normal_after')}>
                      <Input
                        value={ruleForm.newNormalAfter}
                        placeholder={t('anomaly.edit.newNormalPlaceholder')}
                        aria-label={t('anomaly.field.newNormal')}
                        aria-invalid={fieldError('detect.new_normal_after') ? true : undefined}
                        spellCheck={false}
                        className="font-mono text-xs tabular-nums"
                        onChange={e => updateRule({ newNormalAfter: e.target.value })}
                      />
                    </FormRow>

                    <FormRow label={t('anomaly.field.weekly')} overriddenHint={overrides.weekly ? t('anomaly.edit.overriddenHint') : undefined} error={fieldError('weekly')} reset={resetButton('weekly')}>
                      <div className="flex h-8 items-center gap-2">
                        <Switch id={weeklySwitchId} checked={ruleForm.weekly} onCheckedChange={checked => updateRule({ weekly: checked })} />
                        <label htmlFor={weeklySwitchId} className="cursor-pointer select-none text-xs text-muted">
                          {ruleForm.weekly ? t('anomaly.edit.weeklyOn') : t('anomaly.field.weeklyOff')}
                        </label>
                      </div>
                    </FormRow>
                  </>
                )}

                {renderSeveritySelect(ruleForm.severity, v => updateRule({ severity: v }), resetButton('severity'))}
              </dl>

              <div className="border-t border-panel-2 pt-2">
                <button
                  type="button"
                  aria-expanded={advancedOpen}
                  onClick={() => setAdvancedOpen(prev => !prev)}
                  className="motion-fast flex items-center gap-1.5 rounded px-1 py-0.5 text-xs font-medium text-muted transition-colors hover:text-fg"
                >
                  <ChevronRight size={14} aria-hidden className={cx('motion-fast transition-transform', advancedOpen && 'rotate-90')} />
                  <span>{t('anomaly.edit.advanced')}</span>
                  {!advancedOpen && hasAdvancedError && <span className="size-1.5 rounded-full bg-bad" aria-hidden />}
                </button>
                <div className={cx('grid motion-base transition-[grid-template-rows]', advancedOpen ? 'grid-rows-[1fr]' : 'grid-rows-[0fr]')}>
                  <div className="min-h-0 overflow-hidden" inert={!advancedOpen}>
                    <dl className="m-0 grid grid-cols-[minmax(84px,max-content)_minmax(0,1fr)] items-start gap-x-4 gap-y-2.5 pt-2.5 text-[13px] leading-5">
                      <FormRow label={t('anomaly.edit.signalExpr')} error={fieldError('signal.expr')}>
                        <Textarea
                          rows={3}
                          spellCheck={false}
                          value={ruleForm.signalExpr}
                          aria-label={t('anomaly.edit.signalExpr')}
                          aria-invalid={fieldError('signal.expr') ? true : undefined}
                          className="resize-y bg-code-bg font-mono text-xs leading-5 text-code-fg"
                          onChange={e => updateRule({ signalExpr: e.target.value })}
                        />
                      </FormRow>

                      <FormRow label={t('anomaly.edit.signalBy')} error={fieldError('signal.by')}>
                        <TagInput
                          mono
                          value={ruleForm.signalBy}
                          accept={isValidSignalLabel}
                          placeholder={t('anomaly.edit.signalByPlaceholder')}
                          aria-label={t('anomaly.edit.signalBy')}
                          invalid={!!fieldError('signal.by')}
                          onChange={tags => updateRule({ signalBy: tags })}
                        />
                      </FormRow>

                      <FormRow label={t('anomaly.edit.volumeExpr')} error={fieldError('volume.expr')}>
                        <Textarea
                          rows={2}
                          spellCheck={false}
                          value={ruleForm.volumeExpr}
                          aria-label={t('anomaly.edit.volumeExpr')}
                          aria-invalid={fieldError('volume.expr') ? true : undefined}
                          className="resize-y bg-code-bg font-mono text-xs leading-5 text-code-fg"
                          onChange={e => updateRule({ volumeExpr: e.target.value })}
                        />
                      </FormRow>

                      <FormRow label={t('anomaly.edit.volumeMin')} error={fieldError('volume.min')}>
                        <Input
                          inputMode="decimal"
                          value={ruleForm.volumeMin}
                          aria-label={t('anomaly.edit.volumeMin')}
                          aria-invalid={fieldError('volume.min') ? true : undefined}
                          className="font-mono text-xs tabular-nums"
                          onChange={e => updateRule({ volumeMin: e.target.value })}
                        />
                      </FormRow>
                    </dl>
                  </div>
                </div>
              </div>
            </>
          ) : (
            <dl className="m-0 grid grid-cols-[minmax(84px,max-content)_minmax(0,1fr)] items-start gap-x-4 gap-y-2.5 text-[13px] leading-5">
              <FormRow label={t('anomaly.edit.baselineWindow')} error={fieldError('baseline.window')}>
                <Input
                  value={profileForm.baselineWindow}
                  placeholder={t('anomaly.edit.durationPlaceholder')}
                  aria-label={t('anomaly.edit.baselineWindow')}
                  aria-invalid={fieldError('baseline.window') ? true : undefined}
                  spellCheck={false}
                  className="font-mono text-xs tabular-nums"
                  onChange={e => updateProfile({ baselineWindow: e.target.value })}
                />
              </FormRow>

              <FormRow label={t('anomaly.edit.baselineQuantile')} error={fieldError('baseline.quantile')}>
                <Input
                  inputMode="decimal"
                  value={profileForm.baselineQuantile}
                  aria-label={t('anomaly.edit.baselineQuantile')}
                  aria-invalid={fieldError('baseline.quantile') ? true : undefined}
                  className="font-mono text-xs tabular-nums"
                  onChange={e => updateProfile({ baselineQuantile: e.target.value })}
                />
              </FormRow>

              <FormRow label={t('anomaly.edit.excludeRecent')} error={fieldError('baseline.exclude_recent')}>
                <Input
                  value={profileForm.baselineExcludeRecent}
                  placeholder={t('anomaly.edit.durationPlaceholder')}
                  aria-label={t('anomaly.edit.excludeRecent')}
                  aria-invalid={fieldError('baseline.exclude_recent') ? true : undefined}
                  spellCheck={false}
                  className="font-mono text-xs tabular-nums"
                  onChange={e => updateProfile({ baselineExcludeRecent: e.target.value })}
                />
              </FormRow>

              <FormRow label={t('anomaly.field.coverage')} error={fieldError('baseline.min_coverage')}>
                <div className="flex items-center gap-1.5">
                  <Input
                    inputMode="decimal"
                    value={profileForm.baselineMinCoveragePercent}
                    aria-label={t('anomaly.field.coverage')}
                    aria-invalid={fieldError('baseline.min_coverage') ? true : undefined}
                    className="min-w-0 flex-1 font-mono text-xs tabular-nums"
                    onChange={e => updateProfile({ baselineMinCoveragePercent: e.target.value })}
                  />
                  <span className="text-xs text-dim" aria-hidden>%</span>
                </div>
              </FormRow>

              {!isGrowth && (
                <>
                  <FormRow label={t('anomaly.field.weekly')} error={fieldError('seasonal.weekly')}>
                    <div className="flex h-8 items-center gap-2">
                      <Switch
                        id={profileWeeklySwitchId}
                        checked={profileForm.seasonalWeekly}
                        onCheckedChange={checked => updateProfile({
                          seasonalWeekly: checked,
                          seasonalWindow: checked && (!profileForm.seasonalWindow.trim() || profileForm.seasonalWindow.trim() === '0s')
                            ? '1h'
                            : profileForm.seasonalWindow,
                        })}
                      />
                      <label htmlFor={profileWeeklySwitchId} className="cursor-pointer select-none text-xs text-muted">
                        {profileForm.seasonalWeekly ? t('anomaly.edit.weeklyOn') : t('anomaly.field.weeklyOff')}
                      </label>
                    </div>
                  </FormRow>

                  {profileForm.seasonalWeekly && (
                    <FormRow label={t('anomaly.edit.weeklyWindow')} error={fieldError('seasonal.window')}>
                      <Input
                        value={profileForm.seasonalWindow}
                        placeholder={t('anomaly.edit.durationPlaceholder')}
                        aria-label={t('anomaly.edit.weeklyWindow')}
                        aria-invalid={fieldError('seasonal.window') ? true : undefined}
                        spellCheck={false}
                        className="font-mono text-xs tabular-nums"
                        onChange={e => updateProfile({ seasonalWindow: e.target.value })}
                      />
                    </FormRow>
                  )}
                </>
              )}

              <FormRow label={t('anomaly.field.for')} error={fieldError('detect.for')}>
                <Input
                  value={profileForm.for}
                  placeholder={t('anomaly.edit.durationPlaceholder')}
                  aria-label={t('anomaly.field.for')}
                  aria-invalid={fieldError('detect.for') ? true : undefined}
                  spellCheck={false}
                  className="font-mono text-xs tabular-nums"
                  onChange={e => updateProfile({ for: e.target.value })}
                />
              </FormRow>

              <FormRow label={t('anomaly.field.ratio')} error={fieldError('detect.ratio')}>
                <div className="flex items-center gap-1.5">
                  <Input
                    inputMode="decimal"
                    value={profileForm.ratio}
                    aria-label={t('anomaly.field.ratio')}
                    aria-invalid={fieldError('detect.ratio') ? true : undefined}
                    className="min-w-0 flex-1 font-mono text-xs tabular-nums"
                    onChange={e => updateProfile({ ratio: e.target.value })}
                  />
                  <span className="text-xs text-dim" aria-hidden>×</span>
                </div>
              </FormRow>

              {renderAbsoluteMinInput(
                profileForm.absoluteMin,
                profileForm.absoluteMinUnit,
                profileUnitOptions,
                t('anomaly.edit.absoluteMinOptional'),
                v => updateProfile({ absoluteMin: v }),
                u => updateProfile({ absoluteMinUnit: u }),
              )}

              {isGrowth ? (
                <>
                  <FormRow label={t('anomaly.edit.growthWindow')} error={fieldError('growth.window')}>
                    <Input
                      value={profileForm.growthWindow}
                      placeholder={t('anomaly.edit.durationPlaceholder')}
                      aria-label={t('anomaly.edit.growthWindow')}
                      aria-invalid={fieldError('growth.window') ? true : undefined}
                      spellCheck={false}
                      className="font-mono text-xs tabular-nums"
                      onChange={e => updateProfile({ growthWindow: e.target.value })}
                    />
                  </FormRow>

                  <FormRow label={t('anomaly.edit.growthStartWindow')} error={fieldError('growth.start_window')}>
                    <Input
                      value={profileForm.growthStartWindow}
                      placeholder={t('anomaly.edit.durationPlaceholder')}
                      aria-label={t('anomaly.edit.growthStartWindow')}
                      aria-invalid={fieldError('growth.start_window') ? true : undefined}
                      spellCheck={false}
                      className="font-mono text-xs tabular-nums"
                      onChange={e => updateProfile({ growthStartWindow: e.target.value })}
                    />
                  </FormRow>

                  <FormRow label={t('anomaly.edit.growthMinRise')} error={fieldError('growth.min_rise_ratio')}>
                    <div className="flex items-center gap-1.5">
                      <Input
                        inputMode="decimal"
                        value={profileForm.growthMinRisePercent}
                        aria-label={t('anomaly.edit.growthMinRise')}
                        aria-invalid={fieldError('growth.min_rise_ratio') ? true : undefined}
                        className="min-w-0 flex-1 font-mono text-xs tabular-nums"
                        onChange={e => updateProfile({ growthMinRisePercent: e.target.value })}
                      />
                      <span className="text-xs text-dim" aria-hidden>%</span>
                    </div>
                  </FormRow>

                  <FormRow label={t('anomaly.edit.growthDayWindow')} error={fieldError('growth.day_window')}>
                    <Input
                      value={profileForm.growthDayWindow}
                      placeholder={t('anomaly.edit.durationPlaceholder')}
                      aria-label={t('anomaly.edit.growthDayWindow')}
                      aria-invalid={fieldError('growth.day_window') ? true : undefined}
                      spellCheck={false}
                      className="font-mono text-xs tabular-nums"
                      onChange={e => updateProfile({ growthDayWindow: e.target.value })}
                    />
                  </FormRow>
                </>
              ) : (
                <FormRow label={t('anomaly.field.newNormal')} error={fieldError('detect.new_normal_after')}>
                  <Input
                    value={profileForm.newNormalAfter}
                    placeholder={t('anomaly.edit.newNormalPlaceholder')}
                    aria-label={t('anomaly.field.newNormal')}
                    aria-invalid={fieldError('detect.new_normal_after') ? true : undefined}
                    spellCheck={false}
                    className="font-mono text-xs tabular-nums"
                    onChange={e => updateProfile({ newNormalAfter: e.target.value })}
                  />
                </FormRow>
              )}

              {renderSeveritySelect(profileForm.severity, v => updateProfile({ severity: v }))}
            </dl>
          )}

          <footer className="flex flex-col gap-2 border-t border-panel-2 pt-2.5">
            {conflictError && (
              <div role="alert" className="ui-reveal flex flex-wrap items-center justify-between gap-2 rounded-lg border border-warn/40 bg-warn-soft px-3 py-2 text-xs text-fg">
                <span>{conflictError}</span>
                <Button size="sm" onClick={() => void handleReloadAfterConflict()}>{t('anomaly.edit.reload')}</Button>
              </div>
            )}
            {submitError && (
              <p role="alert" className="ui-reveal m-0 rounded-lg border border-bad-line bg-bad-soft px-3 py-2 text-xs text-bad-text">
                {submitError}
              </p>
            )}
            <IssueList issues={unclaimedIssues(issues, claimedPaths)} />
            <div className="flex flex-wrap items-center gap-2">
              {activeEntry.data && <SourceBadge source={activeEntry.data.source} />}
              <span className="flex-1" />
              <Button size="sm" onClick={cancelEdit}>{t('anomaly.edit.cancel')}</Button>
              <Button size="sm" variant="primary" disabled={saveDisabled} onClick={handleSaveClick}>
                {(activeSave.isPending || livePending) && <Spinner size={13} />}
                {t('anomaly.edit.save')}
              </Button>
            </div>
          </footer>
        </div>
      )}

      <SaveDialog
        open={confirm != null}
        onOpenChange={next => { if (!next) setConfirm(null); }}
        title={scope === 'rule'
          ? t('anomaly.edit.saveRuleTitle', { name: anomaly.title || anomaly.rule })
          : t('anomaly.edit.saveCategoryTitle', { category: categoryLabel })}
        changes={confirm?.changes ?? []}
        fields={activeFields}
        pending={activeSave.isPending}
        onConfirm={handleConfirmSave}
      />
      {scope === 'rule' && ruleEntry.data && (
        <RestoreDialog
          open={restoring}
          onOpenChange={setRestoring}
          dir={anomalyRulesDir}
          entry={ruleEntry.data}
          fields={ruleFields}
          onDone={() => {
            setRestoring(false);
            refresh();
            setEditing(false);
          }}
        />
      )}
      {scope !== 'rule' && profileEntry.data && (
        <RestoreDialog
          open={restoring}
          onOpenChange={setRestoring}
          dir={anomalyProfilesDir}
          entry={profileEntry.data}
          fields={profileFields}
          onDone={() => {
            setRestoring(false);
            refresh();
            setEditing(false);
          }}
        />
      )}
    </section>
  );
}
