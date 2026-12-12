import type { ComponentProps, CSSProperties } from 'react';
import { cx } from './cx.js';

export type PicusTheme = 'light' | 'dark';
export type PicusDensity = 'compact' | 'comfortable';
export type PicusStyle = CSSProperties & { [token: `--picus-${string}`]: string | number };
export type PicusProviderProps = Omit<ComponentProps<'div'>, 'style'> & {
  theme?: PicusTheme;
  density?: PicusDensity;
  style?: PicusStyle;
};

/** A local CSS scope, including for SSR. No document mutation, client effect or shared state. */
export function PicusProvider({ theme = 'light', density = 'comfortable', className, ...props }: PicusProviderProps) {
  return <div {...props} className={cx('picus-ui', className)} data-picus-theme={theme} data-picus-density={density} />;
}

export type PicusMarkProps = ComponentProps<'svg'> & { size?: number };

/** The woodpecker in the letter P. The same geometry is used in the Picus favicon. */
export function PicusMark({ size = 24, ...props }: PicusMarkProps) {
  return (
    <svg aria-hidden={props['aria-label'] || props['aria-labelledby'] ? undefined : true} width={size} height={size} viewBox="0 0 32 32" {...props}>
      <path fill="currentColor" fillRule="evenodd" d="M14 4.2a8 8 0 0 1 7.4 4.95L31 10.4l-9.1 3.2A8 8 0 0 1 12 19.95v5.25L6 29.6V12.2a8 8 0 0 1 8-8Zm1.6 4.8a2.1 2.1 0 1 0 0 4.2 2.1 2.1 0 0 0 0-4.2Z" />
      <path fill="var(--picus-brand, currentColor)" d="M11.7 3.6 1 1.4l4.64 7.76A8.9 8.9 0 0 1 11.7 3.6Z" />
    </svg>
  );
}
