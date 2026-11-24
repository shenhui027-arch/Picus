import { AlertTriangle, Bell, BellOff, BellRing, CheckCircle2, ExternalLink } from 'lucide-react';
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { Badge, Button, buttonClass, Popover, PopoverContent, PopoverTrigger, Spinner, toast } from '../../ui';
import { describeError, usePageSubscription, useSubscribePage, useUnsubscribePage } from './api';

export function SubscriptionControl({ pageId }: { pageId: number }) {
  const { t } = useTranslation('reports');
  const subQuery = usePageSubscription(pageId);
  const subscribe = useSubscribePage(pageId);
  const unsubscribe = useUnsubscribePage(pageId);
  const [open, setOpen] = useState(false);

  const data = subQuery.data;
  const subscribed = Boolean(data?.subscribed);
  const missingTarget = data?.target_status === 'missing_target';
  const pending = subscribe.isPending || unsubscribe.isPending;

  if (subQuery.isPending) {
    return (
      <Button size="sm" variant="secondary" disabled aria-label={t('subscription.subscribe')}>
        <Bell size={13} aria-hidden />
        <span className="hidden md:inline">{t('subscription.subscribe')}</span>
      </Button>
    );
  }

  if (subQuery.isError || !data) {
    return null;
  }

  const handleSubscribe = () => {
    if (pending) return;
    if (missingTarget) {
      setOpen(true);
      return;
    }
    subscribe.mutate(undefined, {
      onSuccess: res => {
        if (res.subscribed) {
          toast({ title: t('subscription.subscribedToast'), tone: 'ok' });
        } else {
          setOpen(true);
        }
      },
      onError: err => {
        toast({ title: describeError(err, t('subscription.subscribeFailed')), tone: 'bad' });
      },
    });
  };

  const handleUnsubscribe = () => {
    if (pending) return;
    unsubscribe.mutate(undefined, {
      onSuccess: () => {
        toast({ title: t('subscription.unsubscribedToast'), tone: 'ok' });
        setOpen(false);
      },
      onError: err => {
        toast({ title: describeError(err, t('subscription.unsubscribeFailed')), tone: 'bad' });
      },
    });
  };

  if (!subscribed && !missingTarget) {
    return (
      <Button
        size="sm"
        variant="secondary"
        disabled={pending}
        onClick={handleSubscribe}
        aria-label={t('subscription.subscribe')}
      >
        {subscribe.isPending ? <Spinner size={12} /> : <Bell size={13} aria-hidden />}
        <span className="hidden md:inline">{t('subscription.subscribe')}</span>
      </Button>
    );
  }

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <Button
          size="sm"
          variant="secondary"
          disabled={pending}
          aria-label={subscribed ? t('subscription.subscribed') : t('subscription.subscribe')}
          className={
            subscribed
              ? missingTarget
                ? 'border-warn/45 bg-warn-soft/35 text-warn hover:bg-warn-soft/50'
                : 'border-accent/45 bg-accent-soft/50 text-accent-text hover:bg-accent-soft/70'
              : undefined
          }
        >
          {pending ? (
            <Spinner size={12} />
          ) : missingTarget ? (
            <BellOff size={13} aria-hidden className="text-warn" />
          ) : (
            <BellRing size={13} aria-hidden className="text-accent-fg" />
          )}
          <span className="hidden md:inline">
            {subscribed ? t('subscription.subscribed') : t('subscription.subscribe')}
          </span>
          {!subscribed && missingTarget && (
            <span aria-hidden className="size-1.5 rounded-full bg-warn" />
          )}
        </Button>
      </PopoverTrigger>

      <PopoverContent align="end" className="w-76 space-y-3 p-3.5">
        <div className="space-y-1.5">
          <div className="flex items-center justify-between gap-2 text-xs">
            <span className="text-dim">{t('subscription.statusLabel')}</span>
            <Badge tone={subscribed ? 'ok' : 'neutral'}>
              {subscribed ? t('subscription.statusSubscribed') : t('subscription.statusUnsubscribed')}
            </Badge>
          </div>
          <div className="flex items-center justify-between gap-2 text-xs">
            <span className="text-dim">{t('subscription.targetLabel')}</span>
            <Badge tone={missingTarget ? 'warn' : 'ok'}>
              {missingTarget ? t('subscription.targetMissing') : t('subscription.targetReady')}
            </Badge>
          </div>
        </div>

        {missingTarget ? (
          <div className="space-y-2 rounded-lg border border-warn/35 bg-warn-soft/25 p-2.5 text-xs">
            <div className="flex items-start gap-1.5 font-medium text-warn">
              <AlertTriangle size={14} aria-hidden className="mt-0.5 shrink-0" />
              <span>{t('subscription.missingTargetTitle')}</span>
            </div>
            <p className="m-0 leading-4 text-muted">
              {subscribed
                ? t('subscription.missingTargetSubscribedHint')
                : t('subscription.missingTargetHint')}
            </p>
            <Link
              to="/settings/account"
              onClick={() => setOpen(false)}
              className={buttonClass({ variant: 'primary', size: 'sm' })}
            >
              <span>{t('subscription.bindImAction')}</span>
              <ExternalLink size={12} aria-hidden />
            </Link>
          </div>
        ) : (
          <p className="m-0 text-[11.5px] leading-4 text-muted">{t('subscription.deliveryHint')}</p>
        )}

        {subscribed && (
          <div className="flex justify-end border-t border-panel-2 pt-2.5">
            <Button
              size="sm"
              variant="danger"
              disabled={pending}
              onClick={handleUnsubscribe}
            >
              {unsubscribe.isPending && <Spinner size={12} />}
              <span>{t('subscription.unsubscribe')}</span>
            </Button>
          </div>
        )}
      </PopoverContent>
    </Popover>
  );
}

export function SubscriptionTargetBadge({ pageId }: { pageId: number }) {
  const { t } = useTranslation('reports');
  const subQuery = usePageSubscription(pageId);
  if (!subQuery.data) return null;

  const { subscribed, target_status } = subQuery.data;
  const missing = target_status === 'missing_target';

  if (missing) {
    return (
      <Link
        to="/settings/account"
        className="inline-flex items-center gap-1 text-warn hover:underline print:hidden"
      >
        <span aria-hidden className="text-dim">·</span>
        <AlertTriangle size={12} aria-hidden />
        <span>
          {subscribed ? t('subscription.badgeSubscribedMissing') : t('subscription.badgeMissing')}
        </span>
      </Link>
    );
  }

  return (
    <span className="inline-flex items-center gap-1 text-dim print:hidden">
      <span aria-hidden>·</span>
      <CheckCircle2 size={12} aria-hidden className="text-ok" />
      <span>{subscribed ? t('subscription.badgeSubscribedReady') : t('subscription.badgeReady')}</span>
    </span>
  );
}
