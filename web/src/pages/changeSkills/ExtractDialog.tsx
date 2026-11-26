import { Sparkles } from 'lucide-react';
import { useState, type FormEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useNavigate } from 'react-router';
import {
  Button,
  Dialog,
  DialogContent,
  DialogFooter,
  Field,
  Input,
  Spinner,
  ToggleChips,
  Tooltip,
} from '../../ui';
import { useChangeSkills, useExtractChangeSkill, type PlanKind } from './api';
import { catalogComponents } from './model';

export function ExtractSkillTrigger({
  changeId,
  status,
  defaultComponent,
}: {
  changeId: number;
  status: 'open' | 'closed';
  defaultComponent: string;
}) {
  const { t } = useTranslation('changeSkills', { keyPrefix: 'extract' });
  const { t: tc } = useTranslation('changeSkills');
  const navigate = useNavigate();
  const draftsQuery = useChangeSkills({ changeId }, changeId > 0);
  const extract = useExtractChangeSkill(changeId);

  const [open, setOpen] = useState(false);
  const [component, setComponent] = useState(defaultComponent);
  const [kind, setKind] = useState<'' | PlanKind>('');

  const drafts = draftsQuery.data?.items ?? [];
  const closed = status === 'closed';

  function handleOpenChange(next: boolean) {
    if (!next && extract.isPending) return;
    if (next) {
      extract.reset();
      setComponent(defaultComponent);
      setKind('');
    }
    setOpen(next);
  }

  function handleSubmit(event: FormEvent) {
    event.preventDefault();
    extract.mutate(
      { component: component.trim(), kind },
      {
        onSuccess: created => {
          setOpen(false);
          void navigate(`/change-skills/${created.id}`);
        },
      },
    );
  }

  const triggerButton = (
    <Button
      variant="primary"
      disabled={!closed || extract.isPending}
      onClick={() => handleOpenChange(true)}
    >
      {extract.isPending ? <Spinner /> : <Sparkles size={14} aria-hidden />}
      {extract.isPending ? t('running') : t('action')}
    </Button>
  );

  return (
    <div className="flex flex-wrap items-center gap-2.5">
      {drafts.length > 0 && (
        <Link
          to={drafts.length === 1 ? `/change-skills/${drafts[0].id}` : `/change-skills?change_id=${changeId}`}
          className="motion-fast rounded-lg border border-line bg-panel px-2.5 py-1 text-xs font-medium text-accent-fg transition-colors hover:border-line-strong hover:text-accent-text"
        >
          {t('drafts', { count: drafts.length })}
        </Link>
      )}

      {!closed ? (
        <Tooltip content={t('needsClosed')}>
          <span tabIndex={0} className="inline-flex rounded-lg [&>button]:pointer-events-none">
            {triggerButton}
          </span>
        </Tooltip>
      ) : (
        triggerButton
      )}

      <Dialog open={open} onOpenChange={handleOpenChange}>
        <DialogContent size="sm" title={t('dialogTitle')}>
          <form onSubmit={handleSubmit} className="flex flex-col gap-3.5">
            <Field label={t('component')} hint={t('componentHint')}>
              {control => (
                <div className="flex flex-col gap-2">
                  <Input
                    {...control}
                    data-autofocus
                    value={component}
                    onChange={event => setComponent(event.target.value)}
                    placeholder={defaultComponent || catalogComponents[0]}
                  />
                  <ToggleChips
                    single
                    aria-label={t('component')}
                    value={catalogComponents.includes(component as (typeof catalogComponents)[number]) ? [component] : []}
                    options={catalogComponents.map(item => ({ value: item, label: item }))}
                    onChange={([picked]) => setComponent(picked)}
                  />
                </div>
              )}
            </Field>

            <div className="flex flex-col gap-1.5">
              <span className="text-[13px] font-medium">{t('kind')}</span>
              <ToggleChips<'' | PlanKind>
                single
                aria-label={t('kind')}
                value={[kind]}
                options={[
                  { value: '', label: t('auto') },
                  { value: 'upgrade', label: t('kinds.upgrade') },
                  { value: 'config_change', label: t('kinds.config_change') },
                ]}
                onChange={([picked]) => setKind(picked)}
              />
            </div>

            {extract.isError && (
              <p role="alert" className="ui-reveal m-0 rounded-lg border border-bad-line bg-bad-soft px-3 py-2 text-[13px] text-bad-text">
                {extract.error.message}
              </p>
            )}

            <DialogFooter>
              <Button disabled={extract.isPending} onClick={() => handleOpenChange(false)}>
                {tc('review.cancel')}
              </Button>
              <Button type="submit" variant="primary" disabled={extract.isPending}>
                {extract.isPending && <Spinner />}
                {extract.isPending ? t('running') : t('submit')}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>
    </div>
  );
}
