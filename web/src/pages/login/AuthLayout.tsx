import type { ReactNode } from 'react';
import { LanguageSwitcher } from '../../app/LanguageSwitcher';
import { PicusMark } from '../../app/PicusMark';
import { Showcase } from './Showcase';
import './login.css';

/** Sign-in and first-use password setup keep their controls in the same column. */
export function AuthLayout({ children }: { children: ReactNode }) {
  return (
    <div className="signin">
      <div className="signin-column">
        <header>
          <div className="signin-brand"><PicusMark size={32} />Picus</div>
          <LanguageSwitcher />
        </header>
        <main>{children}</main>
      </div>
      <Showcase />
    </div>
  );
}
