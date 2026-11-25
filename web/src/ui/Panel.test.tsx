import { renderToStaticMarkup } from 'react-dom/server';
import { expect, it, vi } from 'vitest';
import { HomePanel } from '../pages/home/parts';
import { Panel } from './index';

vi.mock('../i18n', () => ({ default: { language: 'en' } }));

it('keeps fixed-height panels the same size and scrolls overflowing content inside', () => {
  // The Node runner has no layout engine, so assert the rendered height and overflow rules.
  for (const Card of [Panel, HomePanel]) {
    const renderCard = (rowCount: number) => renderToStaticMarkup(
      <Card title="Activity" scrollHeight="md">
        <ul>
          {Array.from({ length: rowCount }, (_, index) => <li key={index}>Row {index + 1}</li>)}
        </ul>
      </Card>,
    );

    const shortCard = renderCard(1);
    const longCard = renderCard(20);
    for (const card of [shortCard, longCard]) {
      const sectionClasses = card.match(/^<section\b[^>]*\bclass="([^"]+)"/)?.[1].split(' ');
      expect(sectionClasses).toContain('h-[360px]');
    }
    expect(longCard).toMatch(/<div class="[^"]*\boverflow-y-auto\b[^"]*"><div[^>]*><ul>[\s\S]*<li>Row 20<\/li><\/ul>/);
  }
});
