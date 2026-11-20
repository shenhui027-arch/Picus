import { useId } from 'react';
import { useTranslation } from 'react-i18next';
import { Field, Input, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, Switch, TagInput } from '../../ui';
import type { EmailSecurity, EmailSettings } from './api';

const securities: EmailSecurity[] = ['starttls', 'tls', 'none'];
/** The port each encryption usually goes with; picking an encryption moves a port that was one of these. */
const usualPort: Record<EmailSecurity, number> = { starttls: 587, tls: 465, none: 25 };
const languages = ['', 'zh-CN', 'zh-TW', 'en'] as const;
const address = /^[^\s@<>]+@[^\s@<>]+\.[^\s@<>]+$/;

export const emptyEmail: EmailSettings = { host: '', port: 587, security: 'starttls', username: '', from: '', skip_verify: false, recipients: [], language: '' };

/** Whether the settings can be saved; the server checks them again. */
export function emailReady(e: EmailSettings): boolean {
  return e.host.trim() !== '' && e.port >= 1 && e.port <= 65535 && address.test(e.from.trim().replace(/^.*<|>$/g, '')) && e.recipients.length > 0;
}

/**
 * The SMTP part of an email channel: server and encryption, the account, who it comes from and who gets
 * it. The password is the form's secret field, which keeps the stored one unless something is typed.
 */
export function EmailFields({ value, onChange, password }: {
  value: EmailSettings;
  onChange: (value: EmailSettings) => void;
  /** The form's password field, rendered under the account. */
  password: React.ReactNode;
}) {
  const { t } = useTranslation('notify');
  const verifyId = useId();
  const set = (change: Partial<EmailSettings>) => onChange({ ...value, ...change });
  const plain = value.security === 'none';
  return (
    <>
      <div className="grid grid-cols-[minmax(0,1fr)_96px] gap-3 sm:col-span-2 sm:grid-cols-[minmax(0,1fr)_96px_minmax(0,180px)]">
        <Field label={t('email.host')}>
          {control => <Input {...control} required autoComplete="off" value={value.host} onChange={event => set({ host: event.target.value })} placeholder="smtp.example.com" className="font-mono text-xs" />}
        </Field>
        <Field label={t('email.port')}>
          {control => <Input {...control} required type="number" min={1} max={65535} value={value.port || ''} onChange={event => set({ port: Number(event.target.value) })} className="font-mono text-xs tabular-nums" />}
        </Field>
        <div className="col-span-2 sm:col-span-1">
          <Field label={t('email.security')}>
            {control => (
              <Select value={value.security} onValueChange={next => {
                const security = next as EmailSecurity;
                const port = Object.values(usualPort).includes(value.port) ? usualPort[security] : value.port;
                set({ security, port });
              }}>
                <SelectTrigger {...control}><SelectValue /></SelectTrigger>
                <SelectContent>{securities.map(item => <SelectItem key={item} value={item}>{t(`email.securityOption.${item}`)}</SelectItem>)}</SelectContent>
              </Select>
            )}
          </Field>
        </div>
      </div>
      <Field label={t('email.username')} hint={t('email.usernameHint')}>
        {control => <Input {...control} autoComplete="off" value={value.username} onChange={event => set({ username: event.target.value })} />}
      </Field>
      {password}
      {plain && value.username && <p role="note" className="ui-reveal -mt-1 text-xs text-warn sm:col-span-2">{t('email.plainWarning')}</p>}
      <Field label={t('email.from')} hint={t('email.fromHint')}>
        {control => <Input {...control} required autoComplete="off" value={value.from} onChange={event => set({ from: event.target.value })} placeholder="Picus <alerts@example.com>" />}
      </Field>
      <Field label={t('email.language')}>
        {control => (
          <Select value={value.language || 'default'} onValueChange={next => set({ language: next === 'default' ? '' : next })}>
            <SelectTrigger {...control}><SelectValue /></SelectTrigger>
            <SelectContent>{languages.map(item => <SelectItem key={item || 'default'} value={item || 'default'}>{t(`email.languageOption.${item || 'default'}`)}</SelectItem>)}</SelectContent>
          </Select>
        )}
      </Field>
      <div className="sm:col-span-2">
        <Field label={t('email.recipients')} hint={t('email.recipientsHint')}>
          {control => (
            <TagInput {...control} mono value={value.recipients} onChange={recipients => set({ recipients })} max={50}
              accept={word => address.test(word) && !value.recipients.includes(word)} placeholder="ops@example.com" />
          )}
        </Field>
      </div>
      {!plain && (
        <div className="flex flex-col gap-1 sm:col-span-2">
          <span className="inline-flex items-center gap-2 text-[13px]">
            <Switch id={verifyId} checked={value.skip_verify} onCheckedChange={skip_verify => set({ skip_verify })} />
            <label htmlFor={verifyId}>{t('email.skipVerify')}</label>
          </span>
          {value.skip_verify && <p role="note" className="ui-reveal text-xs text-warn">{t('email.skipVerifyWarning')}</p>}
        </div>
      )}
    </>
  );
}
