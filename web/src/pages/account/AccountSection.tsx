import { useTranslation } from 'react-i18next';
import { languages, type Language } from '../../i18n';
import { useMe } from '../../lib/session';
import { Field, Panel, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, toast, WarningBanner } from '../../ui';
import { PasswordForm } from './PasswordForm';

/** The signed-in user's own settings: who they are, the interface language, and the password. */
export function AccountSection() {
  const { t } = useTranslation('auth', { keyPrefix: 'account' });
  const { t: tp } = useTranslation('auth', { keyPrefix: 'password' });
  const { t: tc, i18n } = useTranslation();
  const me = useMe();
  const user = me.data;
  if (!user) return null;
  return (
    <div className="flex max-w-[560px] flex-col gap-4">
      <Panel title={t('info.title')}>
        <dl className="grid grid-cols-[max-content_minmax(0,1fr)] gap-x-6 gap-y-2 px-4 py-3.5 text-[13px]">
          <dt className="text-muted">{t('info.username')}</dt><dd className="break-all">{user.username}</dd>
          <dt className="text-muted">{t('info.displayName')}</dt>
          <dd className={user.display_name ? 'break-all' : 'text-dim'}>{user.display_name || t('info.notSet')}</dd>
          <dt className="text-muted">{t('info.role')}</dt><dd>{tc(`roles.${user.role}`)}</dd>
        </dl>
      </Panel>
      <Panel title={t('language.title')}>
        <div className="px-4 py-3.5">
          <Field label={t('language.label')} hint={t('language.hint')}>
            {({ id, ...aria }) => (
              <Select value={i18n.resolvedLanguage} onValueChange={code => void i18n.changeLanguage(code as Language)}>
                <SelectTrigger id={id} {...aria}><SelectValue /></SelectTrigger>
                <SelectContent>
                  {languages.map(language => <SelectItem key={language.code} value={language.code}>{language.name}</SelectItem>)}
                </SelectContent>
              </Select>
            )}
          </Field>
        </div>
      </Panel>
      <Panel title={t('password.title')}>
        <div className="flex flex-col gap-3.5 px-4 py-3.5">
          {user.initial_password && <WarningBanner title={t('password.initialWarning')}>{t('password.initialWarningBody')}</WarningBanner>}
          <p className="text-[13px] leading-5 text-muted">{t('password.description')}</p>
          <PasswordForm onDone={() => toast({ title: tp('updated'), tone: 'ok' })} />
        </div>
      </Panel>
    </div>
  );
}
