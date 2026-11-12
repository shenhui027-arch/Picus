import * as Primitive from '@radix-ui/react-switch';
import type { ComponentProps } from 'react';
import { cx } from './cx';

/** An on/off setting that takes effect as soon as it is flipped. It has no text of its own: label it with a `<label htmlFor>` or `aria-label`. */
export function Switch({ className, ...props }: Omit<ComponentProps<typeof Primitive.Root>, 'children'>) {
  return (
    <Primitive.Root
      {...props}
      className={cx('inline-flex h-5 w-9 shrink-0 items-center rounded-full border border-transparent bg-line-strong motion-fast transition-colors disabled:cursor-not-allowed disabled:opacity-60 data-[state=checked]:bg-accent', className)}
    >
      <Primitive.Thumb className="block size-4 translate-x-0.5 rounded-full bg-fg motion-fast transition-transform data-[state=checked]:translate-x-[18px]" />
    </Primitive.Root>
  );
}
