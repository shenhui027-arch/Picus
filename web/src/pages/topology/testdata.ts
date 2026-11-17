import type { NodeKind, NodeStatus, Relation, TopoEdge, TopoNode } from './api';
import { kindLayer } from './labels';

/**
 * A made-up estate for the layout tests: two applications entered through a reverse proxy, a dozen
 * services calling each other (in series, fanning out, and one cycle), the stores they depend on
 * (a primary and a replica database, a cache with replicas and sentinels, a three-broker queue with
 * its coordinators, a column store), a few nodes nothing calls, and the machines and switches it
 * all runs on.
 */
export function sampleGraph(): { nodes: TopoNode[]; edges: TopoEdge[] } {
  const nodes: TopoNode[] = [];
  const edges: TopoEdge[] = [];
  const ids = new Map<string, number>();
  const node = (kind: NodeKind, name: string, subtype = '', extra: Partial<TopoNode> = {}) => {
    const id = nodes.length + 1;
    ids.set(name, id);
    nodes.push({
      id, kind, name, subtype, layer: kindLayer[kind], status: 'ok', reason: null, stale: false, manual: false, discovered: false,
      sources: ['traces'], last_seen_at: '2026-11-01T00:00:00Z',
      presence: { state: 'online', since: null, last_seen_at: '2026-11-01T00:00:00Z', sources: ['traces'] }, ...extra,
    });
  };
  const edge = (relation: Relation, from: string, to: string, stale = false) => {
    const a = ids.get(from);
    const b = ids.get(to);
    if (a === undefined || b === undefined) throw new Error(`unknown node ${a === undefined ? from : to}`);
    edges.push({
      id: `e${edges.length + 1}`, ids: [edges.length + 1], from: a, to: b, relation, stale, manual: false, last_seen_at: null, from_port: '', to_port: '', sources: null,
      presence: { state: stale ? 'disconnected' : 'online', since: null, last_seen_at: null, sources: [] }, objects: [`edge:${a}:${b}:${relation}`],
    });
  };
  const status = (name: string, value: NodeStatus) => { nodes[(ids.get(name) ?? 0) - 1].status = value; };

  node('application', 'shop');
  node('application', 'portal');
  node('application', 'back-office');
  node('application', 'data');
  const shop = ['ingress-proxy', 'web-gateway', 'order-service', 'cart-service', 'user-service', 'payment-service', 'inventory-service', 'search-service',
    'notification-service', 'recommend-service', 'coupon-service', 'shipping-service', 'review-service', 'catalog-service', 'pricing-service', 'risk-service',
    'audit-service', 'message-push', 'file-service'];
  const portal = ['portal-web', 'portal-api', 'content-service', 'auth-service'];
  const data = ['etl-scheduler', 'etl-worker', 'metrics-api'];
  for (const name of shop) node('service', name, '', { namespace: 'shop' });
  for (const name of portal) node('service', name, '', { namespace: 'portal' });
  for (const name of data) node('service', name, '', { namespace: 'data' });
  node('service', 'report-batch', '', { namespace: 'back-office' });
  node('service', 'legacy-cron');
  for (const name of shop) edge('belongs_to', name, 'shop');
  for (const name of portal) edge('belongs_to', name, 'portal');
  for (const name of data) edge('belongs_to', name, 'data');
  edge('belongs_to', 'report-batch', 'back-office');

  const middleware: [string, string][] = [
    ['mysql-primary', 'mysql'], ['mysql-replica', 'mysql'], ['redis-master', 'redis'], ['redis-replica-1', 'redis'], ['redis-replica-2', 'redis'],
    ['redis-sentinel-1', 'redis'], ['redis-sentinel-2', 'redis'], ['redis-sentinel-3', 'redis'], ['kafka-1', 'kafka'], ['kafka-2', 'kafka'], ['kafka-3', 'kafka'],
    ['zookeeper-1', 'zookeeper'], ['zookeeper-2', 'zookeeper'], ['zookeeper-3', 'zookeeper'], ['clickhouse-1', 'clickhouse'], ['clickhouse-2', 'clickhouse'],
    ['search-es-1', 'elasticsearch'], ['search-es-2', 'elasticsearch'], ['nginx@edge-01:80', 'nginx'], ['mongo-archive', 'mongodb'], ['etcd-1', 'etcd'],
    ['memcached-1', 'memcached'], ['memcached-2', 'memcached'], ['minio-1', 'minio'], ['minio-2', 'minio'], ['rabbitmq-1', 'rabbitmq'],
    ['postgres-legacy', 'postgresql'], ['redis@host-b:6380', 'redis'], ['mysql@host-c:3307', 'mysql'],
  ];
  for (const [name, subtype] of middleware) node('middleware', name, subtype);
  node('external', 'payment-gateway');
  node('external', 'object-storage');

  const calls: [string, string[]][] = [
    ['ingress-proxy', ['web-gateway']],
    ['web-gateway', ['order-service', 'cart-service', 'user-service', 'search-service', 'recommend-service', 'catalog-service']],
    ['order-service', ['payment-service', 'inventory-service', 'coupon-service', 'shipping-service', 'user-service', 'pricing-service']],
    ['cart-service', ['inventory-service', 'coupon-service', 'pricing-service']],
    ['payment-service', ['notification-service', 'risk-service']],
    ['shipping-service', ['notification-service']],
    ['recommend-service', ['search-service', 'catalog-service']],
    ['catalog-service', ['review-service', 'pricing-service']],
    // A callback that closes a cycle.
    ['inventory-service', ['order-service']],
    ['portal-web', ['portal-api']],
    ['portal-api', ['content-service', 'auth-service', 'user-service']],
    ['order-service', ['audit-service']],
    ['payment-service', ['audit-service']],
    ['notification-service', ['message-push']],
    ['review-service', ['file-service']],
    ['etl-scheduler', ['etl-worker']],
  ];
  for (const [from, list] of calls) for (const to of list) edge('calls', from, to);
  const deps: [string, string[]][] = [
    ['order-service', ['mysql-primary', 'redis-master', 'kafka-1']],
    ['payment-service', ['mysql-primary', 'kafka-2', 'payment-gateway']],
    ['inventory-service', ['mysql-primary', 'redis-master']],
    ['user-service', ['mysql-replica', 'redis-replica-1']],
    ['cart-service', ['redis-master']],
    ['coupon-service', ['mysql-primary']],
    ['notification-service', ['kafka-1', 'kafka-3']],
    ['shipping-service', ['kafka-3']],
    ['search-service', ['search-es-1', 'search-es-2']],
    ['recommend-service', ['clickhouse-1', 'redis-replica-2']],
    ['review-service', ['mysql-replica']],
    ['risk-service', ['clickhouse-2']],
    ['content-service', ['clickhouse-1', 'object-storage']],
    ['auth-service', ['mysql-replica', 'redis-replica-2']],
    ['audit-service', ['kafka-2']],
    ['file-service', ['object-storage']],
    ['etl-worker', ['kafka-2', 'clickhouse-2']],
    ['metrics-api', ['clickhouse-1']],
  ];
  for (const [from, list] of deps) for (const to of list) edge('depends_on', from, to);
  status('payment-service', 'warn');
  status('mysql-primary', 'bad');
  nodes[(ids.get('mongo-archive') ?? 0) - 1].stale = true;
  edge('depends_on', 'report-batch', 'mongo-archive', true);

  // Where it runs.
  const hosts = ['host-a', 'host-b', 'host-c', 'host-d', 'host-e', 'host-f', 'host-g', 'host-h'];
  for (const name of hosts) node('host', name);
  node('network_device', 'core-switch', 'switch');
  node('network_device', 'access-switch-1', 'switch');
  node('network_device', 'access-switch-2', 'switch');
  node('cluster', 'k8s-main', 'kubernetes');
  for (const name of ['order-deploy', 'cart-deploy', 'user-deploy', 'portal-api-deploy']) node('workload', name, 'deployment');
  for (const name of ['ct-mysql-primary', 'ct-redis-master', 'ct-kafka-1', 'ct-kafka-2', 'ct-kafka-3']) node('container', name);
  [...shop, ...portal, ...data].forEach((name, index) => edge('runs_on', name, hosts[index % 4]));
  middleware.forEach(([name], index) => edge('runs_on', name, hosts[(index % 4) + 4]));
  for (const name of ['order-deploy', 'cart-deploy', 'user-deploy', 'portal-api-deploy']) edge('belongs_to', name, 'k8s-main');
  edge('runs_on', 'ct-mysql-primary', 'host-b');
  edge('runs_on', 'ct-redis-master', 'host-c');
  for (const name of ['ct-kafka-1', 'ct-kafka-2', 'ct-kafka-3']) edge('runs_on', name, 'host-d');
  edge('connects', 'host-a', 'access-switch-1');
  edge('connects', 'host-b', 'access-switch-1');
  edge('connects', 'host-c', 'access-switch-2');
  edge('connects', 'host-d', 'access-switch-2');
  for (const name of hosts.slice(4)) edge('connects', name, 'access-switch-2');
  edge('connects', 'access-switch-1', 'core-switch');
  edge('connects', 'access-switch-2', 'core-switch');
  return { nodes, edges };
}
