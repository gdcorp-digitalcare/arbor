// The batch an agent's receive gets where the host once ran a phase (boot,
// turn, terminate): a boot runs with the boot message in the batch, a
// terminate with the terminate message, a turn over the batch as it is.

import type { AnyMessage } from '../src/types';

const lifecycle = (kind: 'boot' | 'terminate'): AnyMessage =>
  ({ seq: 0, id: kind, kind, from: '', payload: {}, deliverAt: '2026-01-01T00:00:00Z', createdAt: '2026-01-01T00:00:00Z', traceContext: '' }) as unknown as AnyMessage;

export function phase(p: 'boot' | 'turn' | 'terminate', messages: string): string {
  const ms = JSON.parse(messages) as AnyMessage[];
  if (p === 'boot') return JSON.stringify([lifecycle('boot'), ...ms]);
  if (p === 'terminate') return JSON.stringify([...ms, lifecycle('terminate')]);
  return messages;
}
