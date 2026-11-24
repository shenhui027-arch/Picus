import { expect, it } from 'vitest';
import { kubernetesTokenTTLHours } from './kubernetesToken';

it.each([[1, 1], [2, 24], [1000, 24]])('uses a %i-use token for %i hours', (uses, hours) => {
  expect(kubernetesTokenTTLHours(uses)).toBe(hours);
});
