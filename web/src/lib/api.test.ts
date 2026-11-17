import { describe, expect, it, vi } from 'vitest';

// The translations are not what is under test, and loading them needs a browser.
vi.mock('../i18n', () => ({ default: { exists: () => false, t: (key: string) => key } }));

const { apiError, isPasswordChangeRequired, onPasswordChangeRequired } = await import('./api');

describe('password change required', () => {
  it('is announced for every response that carries the code, and only those', () => {
    const heard = vi.fn();
    const stop = onPasswordChangeRequired(heard);
    const refused = apiError(403, { error: '请先修改密码', code: 'auth.password_change_required' });
    apiError(403, { error: '没有权限执行这个操作', code: 'auth.forbidden' });
    apiError(500, null);
    expect(heard).toHaveBeenCalledTimes(1);
    expect(isPasswordChangeRequired(refused)).toBe(true);
    expect(isPasswordChangeRequired(new Error('auth.password_change_required'))).toBe(false);

    stop();
    apiError(403, { error: '请先修改密码', code: 'auth.password_change_required' });
    expect(heard).toHaveBeenCalledTimes(1);
  });
});
