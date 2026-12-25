import { useCallback, useEffect, useMemo, useState } from 'react';
import { isObject, uiArgs } from '../../genui/format';
import type { WhatIfOverrideSnapshot, WhatIfOverridesRegistry } from '../../genui/InteractiveViews';
import { isShowUi } from '../../genui/ShownUi';
import type { WhatIfOverridePayload } from './api';
import type { Message } from './types';

export interface MessageWhatIfTarget {
  stepId: number;
  componentId: string;
  title: string;
}

export interface TurnWhatIfState {
  hasWhatIf: boolean;
  targets: MessageWhatIfTarget[];
  adjustedOverrides: WhatIfOverrideSnapshot[];
  payloadOverrides: WhatIfOverridePayload[];
}

export function whatIfOverrideKey(stepId: number, componentId: string): string {
  return `${stepId}:${componentId}`;
}

function sameValues(a: Record<string, number>, b: Record<string, number>): boolean {
  const keysA = Object.keys(a);
  const keysB = Object.keys(b);
  if (keysA.length !== keysB.length) return false;
  for (const key of keysA) {
    if (!Object.hasOwn(b, key) || Math.abs(a[key] - b[key]) > 1e-9) return false;
  }
  return true;
}

/**
 * Session-only store tracking live WhatIf slider adjustments per conversation.
 * Never mutates the original message; resets cleanly when sliders return to defaults
 * or when switching conversations.
 */
export function useWhatIfOverrides(conversationId: string | undefined) {
  const [overrides, setOverrides] = useState<ReadonlyMap<string, WhatIfOverrideSnapshot>>(() => new Map());

  useEffect(() => {
    setOverrides(prev => (prev.size === 0 ? prev : new Map()));
  }, [conversationId]);

  const report = useCallback((snapshot: WhatIfOverrideSnapshot) => {
    if (!Number.isSafeInteger(snapshot.stepId) || snapshot.stepId <= 0 || !snapshot.componentId.trim()) return;
    const key = whatIfOverrideKey(snapshot.stepId, snapshot.componentId);
    setOverrides(prev => {
      const existing = prev.get(key);
      if (!snapshot.changed) {
        if (!existing) return prev;
        const next = new Map(prev);
        next.delete(key);
        return next;
      }
      if (existing && existing.messageId === snapshot.messageId && sameValues(existing.values, snapshot.values)) {
        return prev;
      }
      const next = new Map(prev);
      next.set(key, snapshot);
      return next;
    });
  }, []);

  const registry = useMemo<WhatIfOverridesRegistry>(() => ({ report }), [report]);
  return { registry, overrides };
}

/**
 * Resolves the exact assistant message that `POST /assistant/conversations/{id}/report`
 * inspects for UI panels (explicit `messageId` when converting a turn, else the latest
 * completed/non-streaming assistant reply with a model).
 */
export function resolveConvertTargetMessage(
  messages: readonly Message[],
  explicitMessageId?: number,
): Message | undefined {
  if (explicitMessageId !== undefined) {
    return messages.find(message => message.id === explicitMessageId);
  }
  for (let i = messages.length - 1; i >= 0; i--) {
    const message = messages[i];
    if (message.role === 'assistant' && message.status !== 'streaming' && message.model_name !== '' && message.id > 0) {
      return message;
    }
  }
  return undefined;
}

/**
 * Extracts active WhatIf component targets from a saved assistant message's `show_ui` steps,
 * honoring `panel_id` replacement semantics so only the latest version of a panel counts.
 */
export function extractMessageWhatIfTargets(message: Message | undefined): MessageWhatIfTarget[] {
  if (!message?.steps?.length) return [];
  const activeSteps: { id: number; args: NonNullable<ReturnType<typeof uiArgs>> }[] = [];
  const slotIndex = new Map<string, number>();

  for (const step of message.steps) {
    if (!isShowUi(step) || !Number.isSafeInteger(step.id) || step.id <= 0) continue;
    const args = uiArgs(step.arguments);
    if (!args) continue;
    const panelId = typeof args.panel_id === 'string' && args.panel_id.trim() ? args.panel_id.trim() : '';
    if (panelId && slotIndex.has(panelId)) {
      activeSteps[slotIndex.get(panelId)!] = { id: step.id, args };
    } else {
      if (panelId) slotIndex.set(panelId, activeSteps.length);
      activeSteps.push({ id: step.id, args });
    }
  }

  const targets: MessageWhatIfTarget[] = [];
  const seen = new Set<string>();
  for (const { id: stepId, args } of activeSteps) {
    for (const raw of args.components) {
      if (!isObject(raw) || raw.component !== 'WhatIf') continue;
      const componentId = typeof raw.id === 'string' ? raw.id.trim() : '';
      if (!componentId) continue;
      const key = whatIfOverrideKey(stepId, componentId);
      if (seen.has(key)) continue;
      seen.add(key);
      const title = typeof raw.title === 'string' ? raw.title.trim() : '';
      targets.push({ stepId, componentId, title });
    }
  }
  return targets;
}

/**
 * Collects WhatIf presence and validated live overrides strictly scoped to the target turn.
 */
export function collectTurnWhatIfState(
  message: Message | undefined,
  overrides: ReadonlyMap<string, WhatIfOverrideSnapshot>,
): TurnWhatIfState {
  const targets = extractMessageWhatIfTargets(message);
  if (targets.length === 0) {
    return { hasWhatIf: false, targets: [], adjustedOverrides: [], payloadOverrides: [] };
  }

  const adjustedOverrides: WhatIfOverrideSnapshot[] = [];
  const payloadOverrides: WhatIfOverridePayload[] = [];
  for (const target of targets) {
    const snap = overrides.get(whatIfOverrideKey(target.stepId, target.componentId));
    if (!snap || !snap.changed || Object.keys(snap.values).length === 0) continue;
    adjustedOverrides.push(snap.title ? snap : { ...snap, title: target.title });
    payloadOverrides.push({
      step_id: target.stepId,
      component_id: target.componentId,
      values: { ...snap.values },
    });
  }

  return {
    hasWhatIf: true,
    targets,
    adjustedOverrides,
    payloadOverrides,
  };
}
