import * as Primitive from '@radix-ui/react-switch';
import type { ComponentProps } from 'react';
import { cx } from './cx';

/** An on/off setting that takes effect as soon as it is flipped. It has no text of its own: label it with a `<label htmlFor>` or `aria-label`. */
export function Switch({ className, ...props }: Omit<ComponentProps<typeof Primitive.Root>, 'children'>) {
  return (
    <Primitive.Root
      {...props}
      className={cx('inline-flex h-5 w-9 shrink-0 items-center rounded-full bg-dim motion-fast transition-colors enabled:hover:bg-muted disabled:cursor-not-allowed disabled:opacity-50 data-[state=checked]:bg-accent data-[state=checked]:enabled:hover:brightness-95 forced-colors:border', className)}
    >
      <Primitive.Thumb className="block size-3.5 translate-x-[3px] rounded-full bg-on-accent motion-base transition-transform data-[state=checked]:translate-x-[19px] forced-colors:bg-fg" />
    </Primitive.Root>
  );
}
