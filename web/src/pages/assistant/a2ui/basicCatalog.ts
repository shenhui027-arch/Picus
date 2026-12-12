import type { ReactCatalogComponent } from '@a2ui/react';
import { Catalog } from '@a2ui/web_core';
import { basicCatalog } from '@a2ui/web_core/catalogs/basic/v1';
import { assistantCatalog } from './catalog';
import components from './components.json';

// Only mixed cards need A2UI's Web Components. The local Icon and the safe functions take precedence.
const names = new Set(components.components);
const basic = [...basicCatalog.components.values()].filter(c => names.has(c.name) && !assistantCatalog.components.has(c.name));

export const fullCatalog = new Catalog<ReactCatalogComponent>(
  assistantCatalog.id,
  assistantCatalog.protocolVersion,
  [...basic, ...assistantCatalog.components.values()],
  [...assistantCatalog.functions.values()],
);
