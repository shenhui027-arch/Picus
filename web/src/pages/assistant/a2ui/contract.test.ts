import { readFileSync } from 'node:fs';
import { dirname, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { describe, expect, it } from 'vitest';
import { fullCatalog } from './basicCatalog';
import { MessageProcessor, type ProcessableMessagePayload } from '@a2ui/web_core';
import { surfaceMessages, uiArgs } from './format';
import { prepareSurface, rendererSurface } from './surface';

const fixture = resolve(dirname(fileURLToPath(import.meta.url)), '../../../../../server/internal/assistant/a2ui_contract_cases.json');
const cases = JSON.parse(readFileSync(fixture, 'utf8')) as Record<string, { valid: boolean; args: unknown }>;

describe('shared show_ui contract', () => {
  for (const [name, sample] of Object.entries(cases)) {
    it(name, () => {
      const args = uiArgs(sample.args);
      const view = args && prepareSurface(args, fullCatalog);
      // Legacy playback may rescue a valid subtree. Only an intact tree is a valid new call.
      expect(!!view && !view.partial && view.args.components.length === args?.components.length).toBe(sample.valid);
      if (sample.valid && view) {
        const processor = new MessageProcessor([fullCatalog], () => {});
        const { render } = rendererSurface(view.args);
        processor.processMessages(surfaceMessages(render) as unknown as ProcessableMessagePayload);
        expect(processor.model.surfacesMap.size).toBe(1);
      }
    });
  }
});
