import {
  Activity, AppWindow, Boxes, Container, Cpu, Database, DatabaseZap, EthernetPort, Globe, HardDrive, Hexagon, Layers, Leaf,
  MessagesSquare, Orbit, Router, Search, Server, ShieldCheck, Split, Workflow, type LucideIcon,
} from 'lucide-react';
import type { Layer, NodeKind } from './api';
import { catalogEntry } from './catalog';

/** The server catalog's icon keys: a component family names one, the console draws it. */
const byIconKey: Record<string, LucideIcon> = {
  database: Database, cache: DatabaseZap, 'document-db': Leaf, queue: MessagesSquare, coordination: Orbit, proxy: Split,
  search: Search, storage: HardDrive, workflow: Workflow, monitoring: Activity, sentinel: ShieldCheck,
};

/** The icon of a catalog icon key; the generic mark for one the console does not know. */
export function iconForKey(key: string | undefined): LucideIcon {
  return (key ? byIconKey[key] : undefined) ?? Hexagon;
}

/** Subtypes that are no component of the catalog: device classes, and what a trace or the server itself calls a peer. */
const bySubtype: Record<string, LucideIcon> = {
  switch: Router, router: Router, 'l3-switch': Router, firewall: ShieldCheck, ap: Router,
  kubernetes: Boxes, database: Database, messaging: MessagesSquare, 'kafka-cluster': MessagesSquare,
};

const byKind: Record<NodeKind, LucideIcon> = {
  application: AppWindow, service: Hexagon, process: Cpu, middleware: Database, external: Globe, host: Server, container: Container,
  network_device: Router, interface: EthernetPort, workload: Layers, cluster: Boxes,
};

/** By the catalog's icon for the subtype (a role shares its family's), else the few non-component subtypes, else by kind. */
export function iconOf(kind: NodeKind | '', subtype = ''): LucideIcon {
  const key = subtype ? catalogEntry(subtype)?.family.icon : undefined;
  return (key ? byIconKey[key] : undefined) ?? bySubtype[subtype] ?? (kind ? byKind[kind] : undefined) ?? Hexagon;
}

/** A layer's accent and subtle card surface tint. Literal class names so Tailwind can see them. */
export const layerAccent: Record<Layer, string> = {
  application: '[--topo-accent:var(--color-topo-app-line)] [--topo-bg:var(--color-topo-app-bg)]',
  service: '[--topo-accent:var(--color-topo-svc-line)] [--topo-bg:var(--color-topo-svc-bg)]',
  workload: '[--topo-accent:var(--color-topo-wl-line)] [--topo-bg:var(--color-topo-wl-bg)]',
  middleware: '[--topo-accent:var(--color-topo-mw-line)] [--topo-bg:var(--color-topo-mw-bg)]',
  device: '[--topo-accent:var(--color-topo-dev-line)] [--topo-bg:var(--color-topo-dev-bg)]',
  network: '[--topo-accent:var(--color-topo-net-line)] [--topo-bg:var(--color-topo-net-bg)]',
};
