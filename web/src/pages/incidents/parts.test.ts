import i18next from 'i18next';
import { describe, expect, it, vi } from 'vitest';
import en from '../../locales/en/incidents.json';
import enChecks from '../../locales/en/hostRulesSecurity.json';
import cn from '../../locales/zh-CN/incidents.json';
import cnChecks from '../../locales/zh-CN/hostRulesSecurity.json';
import tw from '../../locales/zh-TW/incidents.json';
import twChecks from '../../locales/zh-TW/hostRulesSecurity.json';
import { incidentTitle } from './parts';

vi.mock('../../ui', () => ({}));

describe('incidentTitle', () => {
  it('renders system titles from their recorded parameters in all three languages', async () => {
    const locales = i18next.createInstance();
    const bundle = (titles: object, check: string) => ({ incidents: { ...titles, hostCheckTitles: { ssh_root_login: check } } });
    await locales.init({ resources: {
      en: bundle(en, enChecks.ssh_root_login.title),
      'zh-CN': bundle(cn, cnChecks.ssh_root_login.title),
      'zh-TW': bundle(tw, twChecks.ssh_root_login.title),
    } });
    const finding = { title: 'ssh_root_login (node-a)', title_key: 'hostSecurity.title', title_params: { check: 'ssh_root_login', host: 'node-a' } };
    expect(incidentTitle(finding, locales.getFixedT('en'))).toBe(`${enChecks.ssh_root_login.title} (node-a)`);
    expect(incidentTitle(finding, locales.getFixedT('zh-CN'))).toBe(`${cnChecks.ssh_root_login.title}（node-a）`);
    expect(incidentTitle(finding, locales.getFixedT('zh-TW'))).toBe(`${twChecks.ssh_root_login.title}（node-a）`);
    const pod = { title: 'PodRestartingRepeatedly', title_key: 'alertTitles.PodRestartingRepeatedly', title_params: { namespace: 'prod', pod: 'orders' } };
    expect(incidentTitle(pod, locales.getFixedT('en'))).toBe('Pod prod/orders is restarting repeatedly');
    const supplied = { title: 'External alert summary' };
    expect(incidentTitle(supplied, locales.getFixedT('zh-TW'))).toBe(supplied.title);
  });
});
