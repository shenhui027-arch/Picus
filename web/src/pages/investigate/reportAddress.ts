/**
 * The address of an incident page showing one of its investigation reports: `?report=<id>#investigation`,
 * the format notification links use. Picking the latest report (id null) drops the parameter, so
 * the page follows the newest report again. Other parameters are kept.
 */
export function reportAddress(search: string, hash: string, id: number | null): { search: string; hash: string } {
  const params = new URLSearchParams(search);
  if (id === null) params.delete('report');
  else params.set('report', String(id));
  return { search: params.toString(), hash: id === null ? hash : '#investigation' };
}
