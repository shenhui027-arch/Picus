import { createInstance } from 'i18next';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { MemoryRouter } from 'react-router';
import { describe, expect, it, vi } from 'vitest';
import mcp from '../../locales/zh-CN/mcp.json';
import { TooltipProvider } from '../../ui';

vi.mock('../../i18n', async () => ({ default: (await import('i18next')).createInstance() }));

const { buildTokenScopes } = await import('./api');
const { EndpointToolsSection, TokenScopeBadge } = await import('./EndpointDialog');

describe('MCP server scopes and exposed tools display', () => {
  it('defaults token scopes strictly to read_only and adds propose_rules only when explicitly enabled', () => {
    expect(buildTokenScopes(false)).toEqual(['read_only']);
    expect(buildTokenScopes(true)).toEqual(['read_only', 'propose_rules']);
  });

  it('renders token scope badges for read_only vs propose_rules', async () => {
    const i18n = createInstance();
    await i18n.init({ lng: 'zh-CN', resources: { 'zh-CN': { mcp } } });

    const readOnlyHtml = renderToStaticMarkup(
      <I18nextProvider i18n={i18n}>
        <TokenScopeBadge scopes={['read_only']} />
      </I18nextProvider>,
    );
    expect(readOnlyHtml).toContain(mcp.tokens.scopeReadOnly);
    expect(readOnlyHtml).not.toContain(mcp.tokens.scopeReadAndPropose);

    const proposeHtml = renderToStaticMarkup(
      <I18nextProvider i18n={i18n}>
        <TokenScopeBadge scopes={['read_only', 'propose_rules']} />
      </I18nextProvider>,
    );
    expect(proposeHtml).toContain(mcp.tokens.scopeReadAndPropose);
  });

  it('separates read_only tools and propose_rules proposal_tools with link to proposals inbox', async () => {
    const i18n = createInstance();
    await i18n.init({ lng: 'zh-CN', resources: { 'zh-CN': { mcp } } });

    const html = renderToStaticMarkup(
      <MemoryRouter>
        <I18nextProvider i18n={i18n}>
          <TooltipProvider>
            <EndpointToolsSection
              defaultExpanded
              readTools={[
                { name: 'discover_alert_metrics', description: '发现指标', scope: 'read_only' },
                { name: 'validate_and_backtest_alert_rule', description: '回放校验规则', scope: 'read_only' },
                { name: 'simulate_alert_policy', description: '路由模拟', scope: 'read_only' },
                { name: 'test_redaction_pattern', description: '测试脱敏正则', scope: 'read_only' },
                { name: 'translate_observability_query', description: '翻译查询语句', scope: 'read_only' },
              ]}
              proposalTools={[
                { name: 'propose_alert_rule', description: '提交告警规则提案', scope: 'propose_rules' },
                { name: 'propose_alert_policy_change', description: '提交策略变更提案', scope: 'propose_rules' },
                { name: 'propose_redaction_rule', description: '提交脱敏规则提案', scope: 'propose_rules' },
              ]}
            />
          </TooltipProvider>
        </I18nextProvider>
      </MemoryRouter>,
    );

    expect(html).toContain('discover_alert_metrics');
    expect(html).toContain('validate_and_backtest_alert_rule');
    expect(html).toContain('simulate_alert_policy');
    expect(html).toContain('test_redaction_pattern');
    expect(html).toContain('translate_observability_query');
    expect(html).toContain('propose_alert_rule');
    expect(html).toContain('propose_alert_policy_change');
    expect(html).toContain('propose_redaction_rule');
    expect(html).toContain('/incidents?view=rules&amp;proposals=1');
    expect(html).toContain(mcp.endpoint.openProposalsInbox);
  });
});
