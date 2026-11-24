import * as Primitive from '@radix-ui/react-tabs';
import type { ComponentProps } from 'react';
import { cx } from './cx';

export const Tabs = Primitive.Root;

/** Underlined tabs, the same look as the device-type strip on the list pages. */
export function TabsList({ className, ...props }: ComponentProps<typeof Primitive.List>) {
  return <Primitive.List {...props} className={cx('flex gap-1 overflow-x-auto overflow-y-hidden border-b border-line [scrollbar-width:none] [&::-webkit-scrollbar]:hidden', className)} />;
}

export function TabsTrigger({ className, ...props }: ComponentProps<typeof Primitive.Trigger>) {
  return (
    <Primitive.Trigger
      {...props}
      className={cx(
        'motion-fast inline-flex min-h-[34px] shrink-0 items-center gap-1.5 whitespace-nowrap rounded-t-md border-b-2 border-transparent px-3 text-muted transition-colors hover:text-fg focus-visible:-outline-offset-2 disabled:cursor-not-allowed disabled:opacity-60 data-[state=active]:border-accent-fg data-[state=active]:font-semibold data-[state=active]:text-fg',
        className,
      )}
    />
  );
}

export function TabsContent({ className, ...props }: ComponentProps<typeof Primitive.Content>) {
  return <Primitive.Content {...props} className={cx('pt-4', className)} />;
}
