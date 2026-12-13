/** Keep the service list's filters and window across detail and topology, never unrelated route state. */
export function serviceContext(params: URLSearchParams): URLSearchParams {
  const context = new URLSearchParams();
  for (const key of ['range', 'from', 'to', 'q', 'namespace', 'status', 'sort', 'order', 'page']) {
    const value = params.get(key);
    if (value) context.set(key, value);
  }
  return context;
}

export function serviceTopologyHref(id: number, params: URLSearchParams) {
  const context = serviceContext(params);
  context.set('view', 'flow');
  context.set('node', String(id));
  return `/topology?${context}`;
}
