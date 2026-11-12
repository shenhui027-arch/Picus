import type { ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { LanguageSwitcher } from '../../app/LanguageSwitcher';
import { Button, toast } from '../../ui';
import { PasswordForm } from './PasswordForm';

/** The frame around the prompt: a centered column with the language switch in the corner. Kept apart from the content so it can be swapped for the shared sign-in frame. */
function PromptFrame({ children }: { children: ReactNode }) {
  return (
    <div className="relative grid h-full place-items-center overflow-y-auto px-4 py-8">
      <div className="absolute right-4 top-4"><LanguageSwitcher /></div>
      {children}
    </div>
  );
}

/** Shown right after sign-in while the account still uses its initial password. Skippable; `onSkip` remembers that for this tab. */
export function PasswordPrompt({ onSkip }: { onSkip: () => void }) {
  const { t } = useTranslation('auth', { keyPrefix: 'prompt' });
  const { t: tp } = useTranslation('auth', { keyPrefix: 'password' });
  return (
    <PromptFrame>
      <div className="flex w-full max-w-[400px] flex-col gap-4 rounded-xl border border-line bg-panel p-6">
        <div>
          <h1 className="text-lg font-semibold leading-6">{t('title')}</h1>
          <p className="mt-1 text-[13px] leading-5 text-muted">{t('body')}</p>
        </div>
        {/* A successful change turns `initial_password` off in the cached user, which is what leaves this page. */}
        <PasswordForm
          onDone={() => toast({ title: tp('updated'), tone: 'ok' })}
          secondaryAction={<Button variant="ghost" onClick={onSkip}>{t('skip')}</Button>}
        />
      </div>
    </PromptFrame>
  );
}
