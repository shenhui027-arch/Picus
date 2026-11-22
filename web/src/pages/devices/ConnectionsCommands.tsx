import type { ReactNode } from 'react';

/** What to run on the host to register a component's connection and check it, after `lead`, which says why. */
export function ConnectionsCommands({ lead }: { lead: ReactNode }) {
  return (
    <span className="flex max-w-96 flex-col gap-1">
      <span>{lead}</span>
      <code className="font-mono text-xs break-all">sudo picus-edge connections add cache --component redis --address 127.0.0.1:6379 --password-stdin</code>
      <code className="font-mono text-xs">sudo picus-edge connections test</code>
    </span>
  );
}
