import { memo, useMemo } from 'react';
import { MarkdownView } from '../knowledge/MarkdownView';
import { splitBlocks } from './blocks';

const Block = memo(function Block({ text }: { text: string }) {
  return <MarkdownView body={text} />;
});

/** Markdown for text that may still be growing: only the last block is parsed again as it does; the finished ones render once. */
export function MarkdownBlocks({ body }: { body: string }) {
  const blocks = useMemo(() => splitBlocks(body), [body]);
  return (
    <div className="flex min-w-0 flex-col gap-3">
      {blocks.map((text, index) => (
        <Block key={index} text={text} />
      ))}
    </div>
  );
}
