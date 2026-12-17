import { readFileSync } from 'node:fs';
import { dirname, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { describe, expect, it } from 'vitest';
import { fullCatalog } from './basicCatalog';
import { uiArgs } from './format';
import { prepareSurface } from './surface';

const fixture = resolve(dirname(fileURLToPath(import.meta.url)), '../../../../../server/internal/assistant/a2ui_contract_cases.json');
const cases = JSON.parse(readFileSync(fixture, 'utf8')) as Record<string, { valid: boolean; args: unknown }>;

describe('shared show_ui contract', () => {
  for (const [name, sample] of Object.entries(cases)) {
    it(name, () => {
      const args = uiArgs(sample.args);
      const view = args && prepareSurface(args, fullCatalog);
      // Legacy playback may rescue a valid subtree. Only an intact tree is a valid new call.
      expect(!!view && !view.partial && view.args.components.length === args?.components.length).toBe(sample.valid);
    });
  }
});
