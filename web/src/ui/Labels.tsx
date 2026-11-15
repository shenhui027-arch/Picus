/** Key=value labels as small mono chips; a long one is cut short and shown whole on hover. Plain text, never markup. */
export function Labels({ labels }: { labels: Record<string, string> | null | undefined }) {
  const entries = Object.entries(labels ?? {});
  if (entries.length === 0) return <span className="text-dim">—</span>;
  return (
    <span className="flex flex-wrap gap-1">
      {entries.map(([key, value]) => (
        <span key={key} className="max-w-full truncate rounded bg-panel-2 px-1.5 font-mono text-[11.5px] leading-5 text-code-fg" title={`${key}=${value}`}>
          {key}<span className="text-dim">=</span>{value}
        </span>
      ))}
    </span>
  );
}
