/**
 * The Picus mark: a letter P that is a woodpecker (Picus is the woodpecker genus). The stem is the
 * body braced on its tail, the bowl is the head, the counter is the eye; a dagger beak points
 * forward and a crest sweeps back from the crown. web/public/favicon.svg is the same drawing.
 */
export function PicusMark({ size = 24, className }: { size?: number; className?: string }) {
  return (
    <svg aria-hidden width={size} height={size} viewBox="0 0 32 32" className={className}>
      <path className="fill-fg" fillRule="evenodd" d="M14 4.2a8 8 0 0 1 7.4 4.95L31 10.4l-9.1 3.2A8 8 0 0 1 12 19.95v5.25L6 29.6V12.2a8 8 0 0 1 8-8Zm1.6 4.8a2.1 2.1 0 1 0 0 4.2 2.1 2.1 0 0 0 0-4.2Z" />
      <path className="fill-brand" d="M11.7 3.6 1 1.4l4.64 7.76A8.9 8.9 0 0 1 11.7 3.6Z" />
    </svg>
  );
}
