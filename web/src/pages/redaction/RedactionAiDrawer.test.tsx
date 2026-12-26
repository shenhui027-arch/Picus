import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createInstance } from 'i18next';
import type { ReactNode } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { describe, expect, it, vi } from 'vitest';
import enRedaction from '../../locales/en/redaction.json';
import zhRedaction from '../../locales/zh-CN/redaction.json';
import { TooltipProvider } from '../../ui';
import type { TestRedactionResponse } from './api';
import {
  buildPatternSamples,
  parseSampleLines,
  RedactionAiDrawer,
  RedactionTestResults,
  sliceHighlightedSpans,
  utf8ByteToUtf16,
} from './RedactionAiDrawer';

vi.mock('../../i18n', async () => ({ default: (await import('i18next')).createInstance() }));
vi.mock('../../ui', async importOriginal => {
  const ui = await importOriginal<typeof import('../../ui')>();
  return {
    ...ui,
    Drawer: ({ open, title, meta, footer, children }: {
      open: boolean;
      title: ReactNode;
      meta?: ReactNode;
      footer?: ReactNode;
      children: ReactNode;
    }) => (open ? <aside data-drawer><h2>{title}</h2><div>{meta}</div><div>{children}</div><footer>{footer}</footer></aside> : null),
  };
});

async function renderMarkup(element: ReactNode, lng: 'en' | 'zh-CN' = 'zh-CN') {
  const i18n = createInstance();
  await i18n.init({
    lng,
    resources: {
      en: { redaction: enRedaction },
      'zh-CN': { redaction: zhRedaction },
    },
  });
  const client = new QueryClient();
  return renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <TooltipProvider>{element}</TooltipProvider>
      </QueryClientProvider>
    </I18nextProvider>,
  );
}

describe('RedactionAiDrawer & RedactionTestResults', () => {
  it('converts Go RE2 UTF-8 byte offsets accurately for ASCII and CJK samples', () => {
    // "员工号 CORP-204518 登录" -> "员工号 " is 3*3 + 1 = 10 UTF-8 bytes, "CORP-204518" is 11 bytes (10..21)
    const sample = '员工号 CORP-204518 登录';
    expect(utf8ByteToUtf16(sample, 10)).toBe(4);
    expect(utf8ByteToUtf16(sample, 21)).toBe(15);

    const parts = sliceHighlightedSpans(sample, [{ start: 10, end: 21, text: 'CORP-204518' }]);
    expect(parts).toEqual([
      { text: '员工号 ', highlighted: false },
      { text: 'CORP-204518', highlighted: true },
      { text: ' 登录', highlighted: false },
    ]);
  });

  it('highlights positive matches with bg-warn-soft and false positives with bg-bad-soft plus pass-rate badges', async () => {
    const result: TestRedactionResponse = {
      valid: true,
      warnings: ['误伤风险：正则命中了常见安全样本 trace_id'],
      positive_passed: 1,
      positive_total: 2,
      negative_passed: 1,
      negative_total: 2,
      ready_to_save: false,
      positive_results: [
        {
          input: 'user=CORP-204518 opened ticket',
          output: 'user=CORP-[REDACTED] opened ticket',
          matched: true,
          hits: 1,
          spans: [{ start: 10, end: 16, text: '204518' }],
        },
        {
          input: 'operator=CORP-999999',
          output: 'operator=CORP-999999',
          matched: false,
          hits: 0,
          spans: [],
        },
      ],
      negative_results: [
        {
          input: 'trace_id=4bf92f3577b34da6a3ce929d0e0e4736',
          output: 'trace_id=[REDACTED]',
          false_positive: true,
          hits: 1,
          spans: [{ start: 9, end: 41, text: '4bf92f3577b34da6a3ce929d0e0e4736' }],
        },
        {
          input: 'service=checkout version=v1.24.3-rc1',
          output: 'service=checkout version=v1.24.3-rc1',
          false_positive: false,
          hits: 0,
          spans: [],
        },
      ],
    };

    const html = await renderMarkup(<RedactionTestResults result={result} />, 'zh-CN');

    // Pass-rate badges & not-ready status
    expect(html).toContain('正例 1/2 命中');
    expect(html).toContain('反例 1/2 零误伤');
    expect(html).toContain('data-testid="not-ready-to-save"');

    // Safety warning banner
    expect(html).toContain('误伤风险：正则命中了常见安全样本 trace_id');

    // Positive match highlighted with bg-warn-soft alongside masked output
    expect(html).toContain('data-span-tone="positive"');
    expect(html).toContain('bg-warn-soft');
    expect(html).toContain('>204518</mark>');
    expect(html).toContain('[REDACTED]');

    // False positive highlighted with bg-bad-soft
    expect(html).toContain('data-span-tone="falsePositive"');
    expect(html).toContain('bg-bad-soft');
    expect(html).toContain('>4bf92f3577b34da6a3ce929d0e0e4736</mark>');
    expect(html).toContain('data-false-positive="true"');
  });

  it('does not reuse a passing check after its input was edited or count builtin-only masking as a candidate hit', async () => {
    const prior: TestRedactionResponse = {
      valid: true, warnings: [], ready_to_save: true,
      positive_passed: 1, positive_total: 1, negative_passed: 0, negative_total: 0,
      positive_results: [{ input: 'CORP-12', output: '[REDACTED]', hits: 1, matched: true, spans: [] }],
      negative_results: [],
    };
    const html = await renderMarkup(
      <RedactionAiDrawer
        open canEdit onApply={vi.fn()} onClose={vi.fn()}
        initialState={{ pattern: 'CORP-[0-9]+', positiveText: 'different sample', negativeText: '', testResult: prior }}
      />,
    );
    expect(html).toContain('different sample');
    expect(html).not.toContain('data-testid="ready-to-save"');
    expect(html).not.toContain('CORP-12');
    expect(buildPatternSamples({
      ...prior, ready_to_save: false, positive_passed: 0,
      positive_results: [{ ...prior.positive_results[0], hits: 0, matched: false }],
    })).toEqual([]);
  });

  it('shows green ready_to_save badge and builds clean {name, pattern, samples} handoff payload', async () => {
    const passing: TestRedactionResponse = {
      valid: true,
      warnings: [],
      positive_passed: 2,
      positive_total: 2,
      negative_passed: 2,
      negative_total: 2,
      ready_to_save: true,
      positive_results: [
        {
          input: 'user=CORP-204518 ok',
          output: 'user=CORP-[REDACTED] ok',
          matched: true,
          hits: 1,
          spans: [{ start: 10, end: 16, text: '204518' }],
        },
        {
          input: 'user=CORP-908123 ok',
          output: 'user=CORP-[REDACTED] ok',
          matched: true,
          hits: 1,
          spans: [{ start: 10, end: 16, text: '908123' }],
        },
      ],
      negative_results: [
        {
          input: 'trace_id=4bf92f3577b34da6a3ce929d0e0e4736',
          output: 'trace_id=4bf92f3577b34da6a3ce929d0e0e4736',
          false_positive: false,
          hits: 0,
          spans: [],
        },
        {
          input: 'version=v1.24.3-rc1',
          output: 'version=v1.24.3-rc1',
          false_positive: false,
          hits: 0,
          spans: [],
        },
      ],
    };

    const html = await renderMarkup(
      <RedactionAiDrawer
        open
        onClose={vi.fn()}
        canEdit
        canDraft
        onApply={vi.fn()}
        initialState={{
          name: 'corp_employee_id',
          pattern: 'CORP-(?P<s>[0-9]{6})',
          prompt: '脱敏 CORP- 开头的员工编号',
          positiveText: 'user=CORP-204518 ok\nuser=CORP-908123 ok',
          negativeText: 'trace_id=4bf92f3577b34da6a3ce929d0e0e4736\nversion=v1.24.3-rc1',
          explanation: '使用命名捕获组仅脱敏 6 位数字编号。',
          testResult: passing,
        }}
      />,
      'zh-CN',
    );

    expect(html).toContain('data-testid="ready-to-save"');
    expect(html).toContain('正例 2/2 命中');
    expect(html).toContain('反例 2/2 零误伤');
    expect(html).toContain('CORP-(?P&lt;s&gt;[0-9]{6})');
    expect(html).toContain(zhRedaction.ai.generateAndVerify);
    expect(html).toContain(zhRedaction.ai.testRegex);
    expect(html).toContain(zhRedaction.ai.applyToForm);
    expect(html).toContain(zhRedaction.ai.includeBuiltin);
    // include_builtin defaults to true so generated samples match save-time full redaction with builtins
    expect(html).toMatch(
      new RegExp(
        `aria-checked="true"[^>]*aria-label="${zhRedaction.ai.includeBuiltin}"|aria-label="${zhRedaction.ai.includeBuiltin}"[^>]*aria-checked="true"`,
      ),
    );

    // Verify sample extraction for apply-to-form handoff
    expect(parseSampleLines('  a \n\n b \r\n')).toEqual(['a', 'b']);
    expect(buildPatternSamples(passing)).toEqual([
      { input: 'user=CORP-204518 ok', expect: 'user=CORP-[REDACTED] ok' },
      { input: 'user=CORP-908123 ok', expect: 'user=CORP-[REDACTED] ok' },
      { input: 'trace_id=4bf92f3577b34da6a3ce929d0e0e4736', expect: 'trace_id=4bf92f3577b34da6a3ce929d0e0e4736' },
      { input: 'version=v1.24.3-rc1', expect: 'version=v1.24.3-rc1' },
    ]);
  });
});
