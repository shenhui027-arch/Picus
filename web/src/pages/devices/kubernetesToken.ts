export function kubernetesTokenTTLHours(uses: number): number {
  return uses === 1 ? 1 : 24;
}
