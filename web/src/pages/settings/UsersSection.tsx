import { MonitorSmartphone, MoreHorizontal, Plus } from 'lucide-react';
import { useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { formatDateTime, formatRecent } from '../../lib/format';
import { useMe, useTimezone } from '../../lib/session';
import {
  Badge, Button, ConfirmDialog, DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger, EmptyState, IconButton,
  Monogram, Panel, SkeletonRows, StatusPill, Table, TableScroll, TBody, Td, Th, THead, toast, Tooltip, Tr, useArrivals, type Tone,
} from '../../ui';
import { useBindings, useUnbind, type Binding } from '../imbot/api';
import { useUpdateUser, useUsers, type Role, type UserRow } from './api';
import { nameOf } from './parts';
import { PasswordDialog, UserDialog } from './UserDialogs';

const roleTone: Record<Role, Tone> = { admin: 'accent', operator: 'info', viewer: 'neutral' };

type Pending = { kind: 'edit' | 'password' | 'disable'; user: UserRow } | { kind: 'create' };

/** Settings → users and roles: who can sign in and what each of them may do. */
export function UsersSection() {
  const { t } = useTranslation(['users', 'imbot']);
  const users = useUsers();
  const bindings = useBindings();
  const unbind = useUnbind();
  const [unbinding, setUnbinding] = useState<Binding | null>(null);
  const [unbound, setUnbound] = useState<Binding | null>(null);
  const me = useMe();
  const update = useUpdateUser();
  const isNew = useArrivals(users.data?.items.map(user => user.id));
  const [pending, setPending] = useState<Pending | null>(null);
  // Dialogs keep their subject while they close, so their text does not vanish mid-animation.
  const [subject, setSubject] = useState<Pending | null>(null);
  const open = (next: Pending) => { setPending(next); setSubject(next); };
  const close = () => setPending(null);
  const target = subject && subject.kind !== 'create' ? subject.user : null;
  const items = users.data?.items ?? [];

  const setDisabled = (user: UserRow, disabled: boolean) =>
    update.mutate({ id: user.id, disabled }, {
      onSuccess: () => { close(); toast({ title: t(disabled ? 'disable.done' : 'enable.done', { name: nameOf(user) }), tone: 'ok' }); },
      onError: error => toast({ title: error.message, tone: 'bad' }),
    });

  return (
    <div className="flex max-w-[1120px] flex-col gap-4">
      <Panel
        title={<>{t('title')}{users.data && <span className="ml-2 font-normal tabular-nums text-dim">{items.length}</span>}</>}
        actions={users.data && <Button variant="primary" size="sm" onClick={() => open({ kind: 'create' })}><Plus size={15} aria-hidden />{t('create.action')}</Button>}
      >
        {users.isPending && <SkeletonRows rows={4} label={t('loading')} />}
        {users.isError && !users.data && (
          <EmptyState compact tone="bad" title={t('failed')} action={<Button size="sm" onClick={() => void users.refetch()}>{t('retry')}</Button>}>{users.error.message}</EmptyState>
        )}
        {users.data && bindings.isError && (
          <p role="alert" className="ui-reveal flex items-center gap-2 border-b border-panel-2 px-4 py-2 text-[13px] text-bad">
            {t('bindingsFailed')}
            <Button size="sm" variant="ghost" disabled={bindings.isFetching} onClick={() => void bindings.refetch()}>{t('retry')}</Button>
          </p>
        )}
        {users.data && items.length === 0 && <EmptyState compact title={t('empty')} />}
        {users.data && items.length > 0 && (
          <TableScroll aria-label={t('title')}>
            <Table className="settings-users page-enter min-w-[760px]">
              <THead>
                <Tr>
                  <Th>{t('columns.user')}</Th>
                  <Th className="w-px">{t('columns.role')}</Th>
                  <Th className="w-[14%]">{t('columns.im')}</Th>
                  <Th className="w-[26%]">{t('columns.status')}</Th>
                  <Th className="w-[14%]">{t('columns.created')}</Th>
                  <Th className="w-12"><span className="sr-only">{t('columns.actions')}</span></Th>
                </Tr>
              </THead>
              <TBody>
                {items.map(user => (
                  <UserRowView
                    key={user.id}
                    user={user}
                    self={user.id === me.data?.id}
                    arriving={isNew(user.id)}
                    bindings={bindings.data?.items.filter(binding => binding.user_id === user.id)}
                    onUnbind={binding => { setUnbound(binding); setUnbinding(binding); }}
                    onAction={kind => (kind === 'enable' ? setDisabled(user, false) : open({ kind, user }))}
                  />
                ))}
              </TBody>
            </Table>
          </TableScroll>
        )}
      </Panel>

      <UserDialog
        open={pending?.kind === 'create' || pending?.kind === 'edit'}
        user={subject?.kind === 'edit' ? subject.user : null}
        self={subject?.kind === 'edit' && subject.user.id === me.data?.id}
        onClose={close}
      />
      <PasswordDialog open={pending?.kind === 'password'} user={subject?.kind === 'password' ? subject.user : null} onClose={close} />
      <ConfirmDialog
        open={pending?.kind === 'disable'}
        onOpenChange={next => { if (!next) close(); }}
        title={t('disable.title', { name: target ? nameOf(target) : '' })}
        confirm={t('disable.confirm')}
        pending={update.isPending}
        onConfirm={() => target && setDisabled(target, true)}
      >
        {t('disable.body')}
      </ConfirmDialog>
      <ConfirmDialog
        open={unbinding !== null}
        onOpenChange={next => { if (!next) setUnbinding(null); }}
        title={unbound ? t('unbindIm.title', { platform: t(`imbot:platform.${unbound.platform}`), user: unbound.username }) : ''}
        confirm={t('unbindIm.confirm')}
        pending={unbind.isPending}
        onConfirm={() => unbinding && unbind.mutate(unbinding.id, {
          onSuccess: () => { setUnbinding(null); toast({ title: t('unbindIm.done'), tone: 'ok' }); },
          onError: error => toast({ title: error.message, tone: 'bad' }),
        })}
      >
        {t('unbindIm.body')}
      </ConfirmDialog>
    </div>
  );
}

function UserRowView({ user, self, arriving, bindings, onUnbind, onAction }: {
  user: UserRow;
  self: boolean;
  arriving: boolean;
  /** Undefined while they are loading or could not be read: the cell stays empty rather than claim there are none. */
  bindings: Binding[] | undefined;
  onUnbind: (binding: Binding) => void;
  onAction: (kind: 'edit' | 'password' | 'disable' | 'enable') => void;
}) {
  const { t } = useTranslation(['users', 'imbot']);
  const timezone = useTimezone();
  // A disabled account fades back; the menu stays at full strength so it still reads as the way back.
  const faded = `motion-base transition-opacity ${user.disabled ? 'opacity-50' : ''}`;

  return (
    <Tr className={arriving ? 'ui-reveal' : undefined}>
      <Td className={faded}>
        <div className="flex min-w-0 items-center gap-2.5">
          <Monogram name={nameOf(user)} round />
          <div className="flex min-w-0 flex-col">
            <span className="flex min-w-0 items-center gap-1.5">
              <span className="truncate font-medium">{nameOf(user)}</span>
              {self && <Badge tone="accent">{t('you')}</Badge>}
            </span>
            {user.display_name && <span className="truncate font-mono text-xs leading-4 text-dim">{user.username}</span>}
          </div>
        </div>
      </Td>
      <Td className={faded}><Badge tone={roleTone[user.role]}>{t(`roles.${user.role}.name`)}</Badge></Td>
      <Td className={faded}>
        <span className="flex flex-wrap items-center gap-1">
          <span className="text-xs text-dim sm:hidden">{t('columns.im')}</span>
          {bindings?.map(binding => (
            <Tooltip key={binding.id} content={binding.im_name}>
              <span tabIndex={0} className="inline-flex"><Badge>{t(`imbot:platform.${binding.platform}`)}</Badge></span>
            </Tooltip>
          ))}
          {bindings?.length === 0 && <span className="text-dim">—</span>}
        </span>
      </Td>
      <Td className={faded}>
        <span className="flex flex-wrap items-center gap-1.5">
          <StatusPill tone={user.disabled ? 'neutral' : 'ok'}>{user.disabled ? t('status.disabled') : t('status.active')}</StatusPill>
          {user.must_change_password && !user.disabled && (
            <Tooltip content={t('status.mustChangePasswordTip')}>
              <span tabIndex={0} className="inline-flex"><Badge tone="warn">{t('status.mustChangePassword')}</Badge></span>
            </Tooltip>
          )}
          {user.initial_password && !user.disabled && (
            <Tooltip content={t('status.initialPasswordTip')}>
              <span tabIndex={0} className="inline-flex"><Badge tone="warn">{t('status.initialPassword')}</Badge></span>
            </Tooltip>
          )}
          {user.sessions > 0 && (
            <Tooltip content={t('status.sessions', { count: user.sessions })}>
              <span tabIndex={0} className="inline-flex items-center gap-1 text-xs tabular-nums text-dim">
                <MonitorSmartphone size={13} aria-hidden />{user.sessions}
                <span className="sr-only">{t('status.sessions', { count: user.sessions })}</span>
              </span>
            </Tooltip>
          )}
        </span>
      </Td>
      <Td className={`${faded} whitespace-nowrap text-muted`}>
        <span className="mr-1 text-xs text-dim sm:hidden">{t('columns.created')}</span>
        <Tooltip content={formatDateTime(user.created_at, timezone)}>
          <span tabIndex={0} className="rounded-sm">{formatRecent(user.created_at, timezone)}</span>
        </Tooltip>
      </Td>
      <Td className="text-right">
        <DropdownMenu>
          <Tooltip content={t('more')}>
            <DropdownMenuTrigger asChild>
              <IconButton label={t('more')} tooltip={false} className="max-sm:size-9 sm:-mr-1"><MoreHorizontal size={16} aria-hidden /></IconButton>
            </DropdownMenuTrigger>
          </Tooltip>
          <DropdownMenuContent>
            <DropdownMenuItem onSelect={() => onAction('edit')}>{t('menu.edit')}</DropdownMenuItem>
            <SelfLocked self={self}>
              <DropdownMenuItem disabled={self} onSelect={() => onAction('password')}>{t('menu.resetPassword')}</DropdownMenuItem>
            </SelfLocked>
            <SelfLocked self={self}>
              <DropdownMenuItem disabled={self} tone={user.disabled ? undefined : 'danger'} onSelect={() => onAction(user.disabled ? 'enable' : 'disable')}>{user.disabled ? t('menu.enable') : t('menu.disable')}</DropdownMenuItem>
            </SelfLocked>
            {bindings?.map(binding => (
              <DropdownMenuItem key={binding.id} tone="danger" onSelect={() => onUnbind(binding)}>{t('menu.unbindIm', { platform: t(`imbot:platform.${binding.platform}`) })}</DropdownMenuItem>
            ))}
          </DropdownMenuContent>
        </DropdownMenu>
      </Td>
    </Tr>
  );
}

/** A disabled menu item takes no pointer events, so the reason hangs on a wrapper around it. */
function SelfLocked({ self, children }: { self: boolean; children: ReactNode }) {
  const { t } = useTranslation('users');
  if (!self) return children;
  return <Tooltip content={t('selfLocked')} side="left"><div>{children}</div></Tooltip>;
}
