import { describe, expect, it } from 'vitest';
import { byMessage, clickResult, correctionLength, correctionToSend, ratingOf, type Feedback } from './state';

const feedback = (over: Partial<Feedback>): Feedback => ({ id: 1, useful: true, correction: '', created_at: '', updated_at: '', ...over });

describe('feedback state', () => {
  it('takes back the rating given, and replaces it with the other', () => {
    expect(clickResult(null, 'useful')).toBe('useful');
    expect(clickResult('useful', 'useful')).toBe('take');
    expect(clickResult('useful', 'not_useful')).toBe('not_useful');
    expect(clickResult('not_useful', 'not_useful')).toBe('take');
  });
  it('reads the rating of feedback', () => {
    expect(ratingOf(null)).toBeNull();
    expect(ratingOf(feedback({ useful: false }))).toBe('not_useful');
    expect(ratingOf(feedback({}))).toBe('useful');
  });
  it('counts a correction the way the server does', () => {
    expect(correctionLength('  限流😀 ')).toBe(3);
    expect(correctionLength('')).toBe(0);
  });
  it('indexes feedback by reply', () => {
    const map = byMessage([feedback({ id: 1, message_id: 7 }), feedback({ id: 2, report_id: 3 })]);
    expect(map.size).toBe(1);
    expect(map.get(7)?.id).toBe(1);
    expect(byMessage(undefined).size).toBe(0);
  });
});

describe('correctionToSend', () => {
  it('sends "not useful" once, with whatever correction there is', () => {
    expect(correctionToSend(null, '')).toEqual({ useful: false, correction: '' });
    expect(correctionToSend(feedback({ useful: true }), '  限流 ')).toEqual({ useful: false, correction: '限流' });
    expect(correctionToSend(feedback({ useful: false, correction: 'a' }), 'b')).toEqual({ useful: false, correction: 'b' });
  });
  it('sends nothing for an edit that changed nothing', () => {
    expect(correctionToSend(feedback({ useful: false, correction: 'a' }), ' a ')).toBeNull();
  });
});
