import type { ReactNode } from 'react';
import { LanguageSwitcher } from '../../app/LanguageSwitcher';
import { PicusMark } from '../../app/PicusMark';
import { usePublicInfo } from '../../lib/session';
import { Showcase } from './Showcase';

/**
 * The frame of the pages shown before the console: one card floating over the backdrop, the
 * showcase on its left and a quiet column for the form on its right, with the version and the
 * language switch at the foot. On a narrow window the card is the whole page and only the form
 * column is left.
 */
export function AuthLayout({ children }: { children: ReactNode }) {
  const info = usePublicInfo();
  return (
    <div className="auth-backdrop grid h-full place-items-center overflow-y-auto p-8 max-[899px]:p-0">
      <div className="auth-card grid h-[min(720px,100%)] w-[min(1200px,100%)] grid-cols-[58fr_42fr] overflow-hidden rounded-[20px] bg-panel max-[899px]:h-full max-[899px]:w-full max-[899px]:grid-cols-1 max-[899px]:rounded-none max-[899px]:bg-bg max-[899px]:shadow-none">
        <Showcase />
        <div className="flex min-w-0 flex-col overflow-y-auto px-12 pb-5 pt-9 max-[899px]:items-center max-[899px]:px-6 max-[899px]:pt-7">
          <div className="flex w-full items-center gap-2.5 text-lg font-semibold text-white max-[899px]:max-w-[380px]">
            <PicusMark size={28} />Picus
          </div>
          {/* Anchored from the top, so a message appearing in the form moves only what is below it. */}
          <main className="flex w-full flex-1 flex-col pb-6 pt-[clamp(40px,13vh,104px)] max-[899px]:max-w-[380px]">{children}</main>
          <footer className="flex min-h-8 w-full items-center max-[899px]:max-w-[380px]">
            {info.data && <span className="font-mono text-xs text-dim">{info.data.version}</span>}
            <span className="-mr-2.5 ml-auto"><LanguageSwitcher /></span>
          </footer>
        </div>
      </div>
    </div>
  );
}
