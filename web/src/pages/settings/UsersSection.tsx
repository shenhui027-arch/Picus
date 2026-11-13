import { MonitorSmartphone, MoreHorizontal, Plus } from 'lucide-react';
import { useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { formatDateTime, formatRecent } from '../../lib/format';
import { useMe, useSystemInfo } from '../../lib/session';
import {
  Badge, Button, ConfirmDialog, DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger, EmptyState, IconButton,
  Monogram, Panel, StatusPill, Table, TBody, Td, Th, THead, toast, Tooltip, Tr, useArrivals, useLeaving, type Tone,
} from '../../ui';
import { useDeleteUser, useUpdateUser, useUsers, type Role, type UserRow } from './api';
import { nameOf, TableSkeleton } from './parts';
import { PasswordDialog, UserDialog } from './UserDialogs';

export const roleTone: Record<Role, Tone> = { admin: 'accent', operator: 'info', viewer: 'neutral' };

type Pending = { kind: 'edit' | 'password' | 'disable' | 'delete'; user: UserRow } | { kind: 'create' };

/** Settings → users and roles: who can sign in and what each of them may do. */
export function UsersSection() {
  const { t } = useTranslation('users');
  const users = useUsers();
  const me = useMe();
  const update = useUpdateUser();
  const remove = useDeleteUser();
  const leaving = useLeaving();
  const isNew = useArrivals(users.data?.items.map(user => user.id));
  const [pending, setPending] = useState<Pending | null>(null);
  // Dialogs keep their subject while they close, so their text does not vanish mid-animation.
  const [subject, setSubject] = useState<Pending | null>(null);
  const open = (next: Pending) => { setPending(next); setSubject(next); };
  const close = () => setPending(null);
  const target = subject && subject.kind !== 'create' ? subject.user : null;
  const items = users.data?.items.filter(user => !leaving.isHidden(user.id)) ?? [];

  const setDisabled = (user: UserRow, disabled: boolean) =>
    update.mutate({ id: user.id, disabled }, {
      onSuccess: () => { close(); toast({ title: t(disabled ? 'disable.done' : 'enable.done', { name: nameOf(user) }), tone: 'ok' }); },
      onError: error => toast({ title: error.message, tone: 'bad' }),
    });
  const confirmDelete = (user: UserRow) => {
    close();
    leaving.leave(user.id, () =>
      remove.mutate(user.id, {
        onSuccess: () => toast({ title: t('delete.done', { name: nameOf(user) }), tone: 'ok' }),
        onError: error => { leaving.restore(user.id); toast({ title: error.message, tone: 'bad' }); },
      }));
  };

  return (
    <div className="flex max-w-[1120px] flex-col gap-4">
      <Panel
        className="overflow-x-auto"
        title={<>{t('title')}{users.data && <span className="ml-2 font-normal tabular-nums text-dim">{items.length}</span>}</>}
        actions={users.data && <Button variant="primary" size="sm" onClick={() => open({ kind: 'create' })}><Plus size={15} aria-hidden />{t('create.action')}</Button>}
      >
        {users.isPending && <TableSkeleton rows={4} label={t('loading')} />}
        {users.isError && (
          <EmptyState tone="bad" title={t('failed')} action={<Button size="sm" onClick={() => void users.refetch()}>{t('retry')}</Button>}>{users.error.message}</EmptyState>
        )}
        {users.data && (
          <Table className="page-enter min-w-[760px]">
            <THead>
              <Tr>
                <Th>{t('columns.user')}</Th>
                <Th className="w-[14%]">{t('columns.role')}</Th>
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
                  leaveProps={leaving.rowProps(user.id)}
                  onAction={kind => (kind === 'enable' ? setDisabled(user, false) : open({ kind, user }))}
                />
              ))}
            </TBody>
          </Table>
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
        open={pending?.kind === 'delete'}
        onOpenChange={next => { if (!next) close(); }}
        title={t('delete.title', { name: target ? nameOf(target) : '' })}
        confirm={t('delete.confirm')}
        onConfirm={() => target && confirmDelete(target)}
      >
        {t('delete.body')}
      </ConfirmDialog>
    </div>
  );
}

function UserRowView({ user, self, arriving, leaveProps, onAction }: {
  user: UserRow;
  self: boolean;
  arriving: boolean;
  leaveProps: { className?: string; onAnimationEnd?: () => void };
  onAction: (kind: 'edit' | 'password' | 'disable' | 'enable' | 'delete') => void;
}) {
  const { t } = useTranslation('users');
  const timezone = useSystemInfo().data?.site.timezone;
  // A disabled account fades back; the menu stays at full strength so it still reads as the way back.
  const faded = `motion-base transition-opacity ${user.disabled ? 'opacity-50' : ''}`;

  return (
    <Tr onAnimationEnd={event => { if (event.target === event.currentTarget) leaveProps.onAnimationEnd?.(); }} className={`${arriving ? 'ui-reveal' : ''} ${leaveProps.className ?? ''}`}>
      <Td className={faded}>
        <div className="flex min-w-0 items-center gap-2.5">
          <Monogram name={nameOf(user)} round />
          <div className="flex min-w-0 flex-col">
            <span className="flex min-w-0 items-center gap-1.5">
              <span className="truncate font-medium">{nameOf(user)}</span>
              {self && <Badge tone="accent">{t('you')}</Badge>}
            </span>
            <span className="truncate font-mono text-xs leading-4 text-dim">{user.username}</span>
          </div>
        </div>
      </Td>
      <Td className={faded}><Badge tone={roleTone[user.role]}>{t(`roles.${user.role}.name`)}</Badge></Td>
      <Td className={faded}>
        <span className="flex flex-wrap items-center gap-1.5">
          <StatusPill tone={user.disabled ? 'neutral' : 'ok'}>{user.disabled ? t('status.disabled') : t('status.active')}</StatusPill>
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
        <span title={formatDateTime(user.created_at, timezone)}>{formatRecent(user.created_at, timezone)}</span>
      </Td>
      <Td className="text-right">
        <DropdownMenu>
          <Tooltip content={t('more')}>
            <DropdownMenuTrigger asChild>
              <IconButton label={t('more')} tooltip={false} className="-mr-1"><MoreHorizontal size={16} aria-hidden /></IconButton>
            </DropdownMenuTrigger>
          </Tooltip>
          <DropdownMenuContent>
            <DropdownMenuItem onSelect={() => onAction('edit')}>{t('menu.edit')}</DropdownMenuItem>
            <SelfLocked self={self}>
              <DropdownMenuItem disabled={self} onSelect={() => onAction('password')}>{t('menu.resetPassword')}</DropdownMenuItem>
            </SelfLocked>
            <SelfLocked self={self}>
              <DropdownMenuItem disabled={self} onSelect={() => onAction(user.disabled ? 'enable' : 'disable')}>{user.disabled ? t('menu.enable') : t('menu.disable')}</DropdownMenuItem>
            </SelfLocked>
            <DropdownMenuSeparator />
            <SelfLocked self={self}>
              <DropdownMenuItem tone="danger" disabled={self} onSelect={() => onAction('delete')}>{t('menu.delete')}</DropdownMenuItem>
            </SelfLocked>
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
