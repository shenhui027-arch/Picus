import { Copy, Eye, EyeOff, Wand2 } from 'lucide-react';
import { useState, type FormEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { copyToClipboard } from '../../lib/clipboard';
import { ApiError } from '../../lib/api';
import {
  Button, Dialog, DialogContent, DialogFooter, Field, IconButton, InfoTip, Input, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, Spinner, toast, Tooltip,
} from '../../ui';
import { roles, useCreateUser, useResetPassword, useUpdateUser, type Role, type UserRow } from './api';
import { FormError, nameOf, useOpenCount } from './parts';

/** Which field an error code belongs to; the rest go under the form. */
const fieldOf: Record<string, 'username' | 'display_name' | 'role' | 'password'> = {
  'users.username_taken': 'username',
  'users.reserved_username': 'username',
  'users.invalid_username': 'username',
  'users.display_name_too_long': 'display_name',
  'users.invalid_display_name': 'display_name',
  'users.invalid_role': 'role',
  'users.last_admin': 'role',
  'users.password_factory': 'password',
  'auth.password_too_short': 'password',
  'auth.password_too_long': 'password',
};

function useFieldErrors(error: Error | null) {
  const field = error instanceof ApiError && error.code ? fieldOf[error.code] : undefined;
  return { of: (name: string) => (field === name ? error?.message : undefined), rest: field ? undefined : error?.message };
}

/** New user (`user` null) or an existing one's name and role. */
export function UserDialog({ open, user, self, onClose }: { open: boolean; user: UserRow | null; self: boolean; onClose: () => void }) {
  const { t } = useTranslation('users');
  const opened = useOpenCount(open);
  return (
    <Dialog open={open} onOpenChange={next => { if (!next) onClose(); }}>
      <DialogContent
        title={user ? t('edit.title', { name: nameOf(user) }) : t('create.title')}
        description={user ? <span className="font-mono">{user.username}</span> : undefined}
      >
        {user ? <EditForm key={`${user.id}-${opened}`} user={user} self={self} onDone={onClose} /> : <CreateForm key={opened} onDone={onClose} />}
      </DialogContent>
    </Dialog>
  );
}

function CreateForm({ onDone }: { onDone: () => void }) {
  const { t } = useTranslation('users');
  const create = useCreateUser();
  const [username, setUsername] = useState('');
  const [displayName, setDisplayName] = useState('');
  const [role, setRole] = useState<Role>('viewer');
  const [password, setPassword] = useState('');
  const errors = useFieldErrors(create.error);

  const submit = (event: FormEvent) => {
    event.preventDefault();
    create.mutate({ username: username.trim(), display_name: displayName.trim(), role, password }, {
      onSuccess: user => { toast({ title: t('create.done', { name: nameOf(user) }), tone: 'ok' }); onDone(); },
    });
  };

  return (
    <form onSubmit={submit} autoComplete="off" className="flex flex-col gap-3">
      <div className="grid gap-3 sm:grid-cols-2">
        <Field label={t('form.username')} error={errors.of('username')}>
          {control => <Input {...control} data-autofocus required maxLength={64} value={username} onChange={e => { setUsername(e.target.value); create.reset(); }} spellCheck={false} className="font-mono" />}
        </Field>
        <Field label={t('form.displayName')} error={errors.of('display_name')}>
          {control => <Input {...control} maxLength={64} value={displayName} onChange={e => { setDisplayName(e.target.value); create.reset(); }} placeholder={username} />}
        </Field>
      </div>
      <RoleField value={role} onChange={value => { setRole(value); create.reset(); }} error={errors.of('role')} />
      <PasswordField label={t('form.temporaryPassword')} value={password} onChange={value => { setPassword(value); create.reset(); }} error={errors.of('password')} />
      <FormError message={errors.rest} />
      <DialogFooter>
        <Button onClick={onDone}>{t('form.cancel')}</Button>
        <Button type="submit" variant="primary" disabled={create.isPending || !username.trim() || !password}>
          {create.isPending && <Spinner />}
          {t('create.submit')}
        </Button>
      </DialogFooter>
    </form>
  );
}

function EditForm({ user, self, onDone }: { user: UserRow; self: boolean; onDone: () => void }) {
  const { t } = useTranslation('users');
  const update = useUpdateUser();
  const [displayName, setDisplayName] = useState(user.display_name);
  const [role, setRole] = useState<Role>(user.role);
  const errors = useFieldErrors(update.error);
  // Only what changed is sent.
  const patch = { ...(displayName.trim() !== user.display_name && { display_name: displayName.trim() }), ...(role !== user.role && { role }) };
  const dirty = Object.keys(patch).length > 0;

  const submit = (event: FormEvent) => {
    event.preventDefault();
    if (!dirty) return onDone();
    update.mutate({ id: user.id, ...patch }, {
      onSuccess: saved => { toast({ title: t('edit.done', { name: nameOf(saved) }), tone: 'ok' }); onDone(); },
    });
  };

  return (
    <form onSubmit={submit} autoComplete="off" className="flex flex-col gap-3">
      <Field label={t('form.displayName')} error={errors.of('display_name')}>
        {control => <Input {...control} data-autofocus maxLength={64} value={displayName} onChange={e => { setDisplayName(e.target.value); update.reset(); }} placeholder={user.username} />}
      </Field>
      <RoleField value={role} onChange={value => { setRole(value); update.reset(); }} error={errors.of('role')} locked={self} />
      <FormError message={errors.rest} />
      <DialogFooter>
        <Button onClick={onDone}>{t('form.cancel')}</Button>
        <Button type="submit" variant="primary" disabled={update.isPending || !dirty}>
          {update.isPending && <Spinner />}
          {t('form.save')}
        </Button>
      </DialogFooter>
    </form>
  );
}

function RoleField({ value, onChange, error, locked }: { value: Role; onChange: (role: Role) => void; error?: string; locked?: boolean }) {
  const { t } = useTranslation('users');
  const label = (
    <span className="inline-flex items-center gap-1">
      {t('form.role')}
      <InfoTip side="right">{locked ? t('selfLocked') : t('form.roleTip')}</InfoTip>
    </span>
  );
  return (
    <Field label={label} error={error}>
      {control => (
        <Select value={value} disabled={locked} onValueChange={next => onChange(next as Role)}>
          <SelectTrigger {...control}><SelectValue /></SelectTrigger>
          <SelectContent>
            {roles.map(role => <SelectItem key={role} value={role}>{t(`roles.${role}.name`)}</SelectItem>)}
          </SelectContent>
        </Select>
      )}
    </Field>
  );
}

/** A password field with show, copy and generate: an admin hands the result to the user. */
function PasswordField({ label, value, onChange, error, autoFocus }: { label: string; value: string; onChange: (value: string) => void; error?: string; autoFocus?: boolean }) {
  const { t } = useTranslation('users');
  const [shown, setShown] = useState(false);
  const copy = () => copyToClipboard(value).then(
    ok => toast({ title: t(ok ? 'password.copied' : 'password.copyFailed'), tone: ok ? 'info' : 'bad' }),
  );
  return (
    <Field label={label} error={error}>
      {control => (
        <div className="flex items-center gap-2">
          <div className="relative min-w-0 flex-1">
            <Input
              {...control} type={shown ? 'text' : 'password'} required data-autofocus={autoFocus || undefined} autoComplete="new-password" value={value} onChange={e => onChange(e.target.value)}
              spellCheck={false} className="pr-16 font-mono"
            />
            <span className="absolute inset-y-0 right-0.5 flex items-center">
              <IconButton label={shown ? t('password.hide') : t('password.show')} onClick={() => setShown(v => !v)} className="size-6">
                {shown ? <EyeOff size={14} aria-hidden /> : <Eye size={14} aria-hidden />}
              </IconButton>
              <IconButton label={t('password.copy')} disabled={!value} onClick={() => void copy()} className="size-6"><Copy size={13} aria-hidden /></IconButton>
            </span>
          </div>
          <Tooltip content={t('password.generateTip')}>
            <Button onClick={() => { onChange(generatePassword()); setShown(true); }} className="h-8"><Wand2 size={14} aria-hidden />{t('password.generate')}</Button>
          </Tooltip>
        </div>
      )}
    </Field>
  );
}

// No look-alike characters (0/O, 1/l/I), so a password read out or copied by hand survives.
const alphabet = 'ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789';

function generatePassword(length = 14): string {
  const bytes = crypto.getRandomValues(new Uint32Array(length));
  return Array.from(bytes, byte => alphabet[byte % alphabet.length]).join('');
}

/** A new password for someone else: their sessions end and they choose their own at next sign-in. */
export function PasswordDialog({ open, user, onClose }: { open: boolean; user: UserRow | null; onClose: () => void }) {
  const { t } = useTranslation('users');
  const opened = useOpenCount(open);
  return (
    <Dialog open={open} onOpenChange={next => { if (!next) onClose(); }}>
      <DialogContent title={t('password.title', { name: user ? nameOf(user) : '' })} description={t('password.body')}>
        {user && <PasswordForm key={`${user.id}-${opened}`} user={user} onDone={onClose} />}
      </DialogContent>
    </Dialog>
  );
}

function PasswordForm({ user, onDone }: { user: UserRow; onDone: () => void }) {
  const { t } = useTranslation('users');
  const reset = useResetPassword();
  const [password, setPassword] = useState('');
  const errors = useFieldErrors(reset.error);
  const submit = (event: FormEvent) => {
    event.preventDefault();
    reset.mutate({ id: user.id, password }, {
      onSuccess: () => { toast({ title: t('password.done', { name: nameOf(user) }), tone: 'ok' }); onDone(); },
    });
  };
  return (
    <form onSubmit={submit} autoComplete="off" className="flex flex-col gap-3">
      <PasswordField autoFocus label={t('form.newPassword')} value={password} onChange={value => { setPassword(value); reset.reset(); }} error={errors.of('password')} />
      <FormError message={errors.rest} />
      <DialogFooter>
        <Button onClick={onDone}>{t('form.cancel')}</Button>
        <Button type="submit" variant="danger" disabled={reset.isPending || !password}>
          {reset.isPending && <Spinner />}
          {t('password.submit')}
        </Button>
      </DialogFooter>
    </form>
  );
}
