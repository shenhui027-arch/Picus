import { useTranslation } from 'react-i18next';
import type { FieldSpec } from '../../../ui/catalog';
import { catalogEntry } from '../catalog';
import { iconForKey } from '../icons';
import type { PortUse } from './api';

/** A component family's icon by its catalog key. */
export function FamilyIcon({ icon, size = 16, className }: { icon?: string; size?: number; className?: string }) {
  const Icon = iconForKey(icon);
  return <Icon size={size} aria-hidden className={className} />;
}

/** How the topology rules read in the reader's language: fields, port uses, kinds, device types. */
export function useWords() {
  const { t, i18n } = useTranslation('topoRules');
  const known = (key: string) => i18n.exists(key, { ns: 'topoRules' });
  return {
    hitField: (field: string) => t(`hit.${field}`, { defaultValue: field }),
    portUse: (use: string) => (use ? (known(`use.${use}`) ? t(`use.${use}`) : use) : t('use.none')),
    port: (p: PortUse) => (p.use ? `${p.port} ${known(`use.${p.use}`) ? t(`use.${p.use}`) : p.use}` : String(p.port)),
    roleName: (family: string, role: string) => catalogEntry(`${family}_${role.toLowerCase()}`)?.role?.display ?? role,
    kind: (kind: string) => t(`kind.${kind || 'unknown'}`, { defaultValue: kind }),
    icon: (icon: string) => t(`icon.${icon || 'generic'}`, { defaultValue: icon }),
    subtype: (subtype: string) => (subtype ? t(`subtype.${subtype}`, { defaultValue: subtype }) : t('subtype.none')),
    deviceKind: (kind: string) => t(`deviceKind.${kind || 'network'}`, { defaultValue: kind }),
    table: (table: string) => t(`table.${table}.name`, { defaultValue: table }),
    column: (table: string, column: string) => (known(`table.${table}.columns.${column}`) ? t(`table.${table}.columns.${column}`) : column),
    enumName: (table: string, name: string) => (known(`table.${table}.enums.${name}`) ? t(`table.${table}.enums.${name}`) : name),
  };
}

/** The component form's fields for the version history, save and restore previews. */
export function useComponentFields(): FieldSpec[] {
  const { t } = useTranslation('topoRules');
  const w = useWords();
  const portText = (v: unknown) => (v && typeof v === 'object' ? w.port(v as PortUse) : String(v));
  const roleText = (v: unknown) => (v && typeof v === 'object' ? ((v as { display?: string; role?: string }).display || (v as { role?: string }).role || '') : String(v));
  const match = (prefix: string, role?: (m: string[]) => string): FieldSpec[] => ['process', 'weak_process', 'process_with_suffix', 'main_class', 'image'].map(key => ({
    path: `${prefix}match.${key}`,
    label: (m: string[]) => (role ? t('field.roleOf', { role: role(m), field: t(`field.match.${key}`) }) : t(`field.match.${key}`)),
  }));
  const roleLabel = (m: string[]) => m[0];
  return [
    { path: 'family', hidden: true },
    { path: 'samples', hidden: true },
    { path: 'display', label: t('field.display') },
    { path: 'icon', label: t('field.icon'), format: v => w.icon(String(v ?? '')) },
    { path: 'kind', label: t('field.kind'), format: v => w.kind(String(v ?? '')) },
    { path: 'traits', label: t('field.traits'), format: v => t(`trait.${String(v)}`, { defaultValue: String(v) }) },
    ...match(''),
    { path: 'ports[port=*].use', label: ([p]) => t('field.portUse', { port: p }), format: v => w.portUse(String(v ?? '')) },
    { path: 'ports', label: t('field.ports'), format: portText },
    { path: 'roles[role=*].display', label: m => t('field.roleOf', { role: roleLabel(m), field: t('field.display') }) },
    { path: 'roles[role=*].required_port', label: m => t('field.roleOf', { role: roleLabel(m), field: t('field.requiredPort') }) },
    ...match('roles[role=*].', roleLabel),
    { path: 'roles[role=*].ports', label: m => t('field.roleOf', { role: roleLabel(m), field: t('field.ports') }), format: portText },
    { path: 'roles', label: t('field.roles'), format: roleText },
  ];
}
