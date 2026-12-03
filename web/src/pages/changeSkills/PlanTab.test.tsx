import { createInstance } from 'i18next';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { expect, it, vi } from 'vitest';
import changeSkills from '../../locales/en/changeSkills.json';
import type { ChangeSkillDraft } from './api';
import { PlanTab, planTargetId, scrollToPlanTarget } from './PlanTab';

vi.mock('../../i18n', () => ({ default: { language: 'en' } }));

it('renders the element a focused step scrolls to', async () => {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: { en: { changeSkills } } });
  const target = { step: 'prepare' };
  const draft = {
    plan: { steps: [{ id: 'prepare', phase: 'precheck', role: 'operator', title: 'Prepare', executable: false, evidence: [] }] },
    findings: [],
  } as unknown as ChangeSkillDraft;
  const html = renderToStaticMarkup(
    <I18nextProvider i18n={i18n}><PlanTab draft={draft} focusedTarget={target} onJumpToEvidence={vi.fn()} /></I18nextProvider>,
  );
  expect(planTargetId(target)).toBe('plan-step-prepare');
  expect(html).toContain('id="plan-step-prepare"');
  expect(planTargetId({ field: 'rollback' })).toBe('plan-rollback');
  expect(html).toContain('id="plan-rollback"');
  expect(planTargetId({ field: 'unknown' })).toBe('');
});

it.each([[true, 'auto'], [false, 'smooth']] as const)(
  'jumps to the selected step with reduced motion %s', (reduced, behavior) => {
    const scrollIntoView = vi.fn();
    const getElementById = vi.fn(() => ({ scrollIntoView }));
    vi.stubGlobal('window', { matchMedia: () => ({ matches: reduced }) });
    vi.stubGlobal('document', { getElementById });
    try {
      scrollToPlanTarget('plan-step-prepare');
      expect(getElementById).toHaveBeenCalledWith('plan-step-prepare');
      expect(scrollIntoView).toHaveBeenCalledWith({ behavior, block: 'center' });
    } finally {
      vi.unstubAllGlobals();
    }
  },
);
