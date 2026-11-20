import {
  Activity, AppWindow, Boxes, Container, Cpu, Database, DatabaseZap, EthernetPort, Globe, HardDrive, Hexagon, Layers, Leaf,
  MessagesSquare, Orbit, Router, Search, Server, ShieldCheck, Split, Workflow, type LucideIcon,
} from 'lucide-react';
import type { Layer, NodeKind } from './api';

/** What a node is, at a glance: by the source's subtype where it says more than the kind. */
const bySubtype: Record<string, LucideIcon> = {
  mysql: Database, mariadb: Database, postgresql: Database, clickhouse: Database, starrocks: Database, doris: Database, database: Database, mongodb: Leaf,
  hdfs: HardDrive, dolphinscheduler: Workflow, flink: Workflow, spark: Workflow, yarn: Workflow,
  redis: DatabaseZap, valkey: DatabaseZap, memcached: DatabaseZap, 'redis-sentinel': ShieldCheck,
  kafka: MessagesSquare, 'kafka-cluster': MessagesSquare, rabbitmq: MessagesSquare, nats: MessagesSquare, messaging: MessagesSquare,
  zookeeper: Orbit, etcd: Orbit,
  nginx: Split, haproxy: Split, envoy: Split,
  prometheus: Activity, elasticsearch: Search, minio: HardDrive,
  switch: Router, router: Router, 'l3-switch': Router, firewall: ShieldCheck, ap: Router,
  kubernetes: Boxes,
};

const byKind: Record<NodeKind, LucideIcon> = {
  application: AppWindow, service: Hexagon, process: Cpu, middleware: Database, external: Globe, host: Server, container: Container,
  network_device: Router, interface: EthernetPort, workload: Layers, cluster: Boxes,
};

/** By subtype, else by its family (`doris` of `doris_be`: a component's roles share an icon), else by kind. */
export function iconOf(kind: NodeKind | '', subtype = ''): LucideIcon {
  return bySubtype[subtype] ?? bySubtype[subtype.split('_')[0]] ?? (kind ? byKind[kind] : undefined) ?? Hexagon;
}

/** A layer's accent: the thin bar and the icon of its nodes, the dot of its band. Literal class names so Tailwind can see them. */
export const layerAccent: Record<Layer, string> = {
  application: '[--topo-accent:var(--color-topo-app-line)]',
  service: '[--topo-accent:var(--color-topo-svc-line)]',
  workload: '[--topo-accent:var(--color-topo-wl-line)]',
  middleware: '[--topo-accent:var(--color-topo-mw-line)]',
  device: '[--topo-accent:var(--color-topo-dev-line)]',
  network: '[--topo-accent:var(--color-topo-net-line)]',
};
