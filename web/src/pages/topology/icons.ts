import {
  Activity, Database, DatabaseZap, HardDrive, Hexagon, Leaf, MessagesSquare, Orbit, Search, ShieldCheck,
  Split, Workflow, type LucideIcon,
} from 'lucide-react';

/** The server catalog's icon keys: a component family names one, the console draws it. */
const byIconKey: Record<string, LucideIcon> = {
  database: Database, cache: DatabaseZap, 'document-db': Leaf, queue: MessagesSquare, coordination: Orbit, proxy: Split,
  search: Search, storage: HardDrive, workflow: Workflow, monitoring: Activity, sentinel: ShieldCheck,
};

/** The icon of a catalog icon key; the generic mark for one the console does not know. */
export function iconForKey(key: string | undefined): LucideIcon {
  return (key ? byIconKey[key] : undefined) ?? Hexagon;
}
