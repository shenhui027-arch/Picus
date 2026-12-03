import { expect, it } from 'vitest';
import { reportAddress } from './reportAddress';

it('names the picked report in the address and keeps other parameters', () => {
  expect(reportAddress('?tab=postmortem&report=7', '', 9)).toEqual({ search: 'tab=postmortem&report=9', hash: '#investigation' });
  expect(reportAddress('', '#timeline', 9)).toEqual({ search: 'report=9', hash: '#investigation' });
});

it('drops the report when the latest one is picked, leaving the hash alone', () => {
  expect(reportAddress('?report=7&tab=postmortem', '#investigation', null)).toEqual({ search: 'tab=postmortem', hash: '#investigation' });
  expect(reportAddress('?report=7', '', null)).toEqual({ search: '', hash: '' });
});
