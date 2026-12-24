import { picusBody, picusCrest } from './picusPaths.js';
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
      <path fill="currentColor" fillRule="evenodd" d={picusBody} />
      <path fill="var(--picus-brand, currentColor)" d={picusCrest} />
    </svg>
  );
}
