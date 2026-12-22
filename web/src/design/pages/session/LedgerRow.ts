// The Ledger's row, literally (docs/2026-11-07-design-console-pages.md §3.8.5, rebuilt
// 2026-11-11): what the step recorded, slot by slot, in commit order, with the
// node's served previews and nothing told. The story is the Activity page's
// (view/activity, the node's own sentences); a row links to the act that
// tells it (`row.activity`). Pure, so the page, the drawer and the tests read
// the same lines.
//
//   summary    the behavior's own line for the step (`arbor.summary`)
//   consumed   each message: its kind, its sender (an actor, a person, the
//              outside), the step that sent it, the call it answered, in short
//   model      the model call: model, tokens, what it said, the tools it chose
//   called     each recorded call: the tool, its arguments, its state, its
//              result in short, the step that recorded the result (S5)
//   result     each call result the step recorded (a tool run, an answer)
//   sent       each message: its kind, its addressee (an actor, the outbox), a
//              spawn, a peer's address, a timer's due time, in short
//   withdrew   each pending message taken back
//   state      it changed its actor's state (and the keys, where known);
//              the bindings, the memory notes, its actor's close
//   notes      the behavior's notes' types
import type { LedgerCall, LedgerStepRead as LedgerStep, SessionLedgerRead } from '../../data/ledgerViews';
import { callsOf } from './LedgerWords';
import type { Hold } from './LedgerExchange';

/** A run of a record line: words, an actor's name, a tool, quoted content, a code value. */
export type RecordPart =
  | { k: 'text'; v: string }
  | { k: 'actor'; v: string }
  | { k: 'tool'; v: string }
  | { k: 'quote'; v: string }
  | { k: 'code'; v: string }
  | { k: 'step'; v: string; step: number };

export type Slot = 'summary' | 'consumed' | 'model' | 'called' | 'result' | 'sent' | 'withdrew' | 'state' | 'notes';

export interface RecordLine {
  slot: Slot;
  parts: RecordPart[];
  tone?: 'bad' | 'warn';
}

const t = (v: string): RecordPart => ({ k: 'text', v });
const actor = (v: string): RecordPart => ({ k: 'actor', v });
const tool = (v: string): RecordPart => ({ k: 'tool', v });
const code = (v: string): RecordPart => ({ k: 'code', v });
const quote = (v: string | undefined): RecordPart[] => (v ? [t(': '), { k: 'quote', v }] : []);
const stepRef = (n: number, words = `step ${n}`): RecordPart => ({ k: 'step', v: words, step: n });

/** The notes every step carries, the runtime's own: listed, never lines of their own beside the slot they describe. */
const PLAIN_NOTES = new Set(['arbor.state', 'arbor.summary', 'arbor.labels', 'arbor.bound']);

/** A row's record, slot by slot, in the order a commit holds them. */
export function recordOf(r: LedgerStep): RecordLine[] {
  const out: RecordLine[] = [];
  if (r.summary) out.push({ slot: 'summary', parts: [{ k: 'quote', v: r.summary }] });
  for (const c of r.consumed) {
    const from = c.from !== null ? [t(' from '), actor(c.from)] : c.speaker ? [t(' from '), t(c.speaker)] : c.kind === 'boot' ? [] : [t(' from outside')];
    out.push({ slot: 'consumed', parts: [
      code(c.kind), ...from,
      ...(c.fromStep !== undefined ? [t(', sent at '), stepRef(c.fromStep)] : []),
      ...(c.answers ? [t(', answering '), code(c.answers)] : []),
      ...quote(c.preview),
    ] });
  }
  if (r.model) {
    const n = (x: number | undefined) => (x ?? 0).toLocaleString('en-US');
    out.push({ slot: 'model', parts: [
      code(r.model.model ?? 'a model'), t(` · ${n(r.model.tokensIn)} in, ${n(r.model.tokensOut)} out`),
      ...quote(r.model.textPreview),
      ...(r.model.toolCalls?.length ? [t(r.model.textPreview ? '; chose ' : ', chose '), ...r.model.toolCalls.flatMap((x, i) => (i === 0 ? [tool(x)] : [t(', '), tool(x)]))] : []),
    ] });
  }
  for (const c of callsOf(r)) {
    out.push({ slot: 'called', tone: c.error || c.state === 'failed' ? 'bad' : c.open ? 'warn' : undefined, parts: [
      tool(c.tool), ...(c.argsPreview ? [t('('), code(c.argsPreview), t(')')] : []),
      t(` → ${c.state}${c.open ? ', waiting on a person' : ''}`),
      ...quote(c.resultPreview),
      ...(c.resultStep !== undefined && c.resultStep !== r.step ? [t(' · result at '), stepRef(c.resultStep)] : []),
    ] });
  }
  for (const x of r.results ?? []) {
    out.push({ slot: 'result', tone: x.error ? 'bad' : undefined, parts: [tool(x.tool), ...(x.error ? [t(' failed')] : []), ...quote(x.preview), ...(x.durationMs !== undefined ? [t(` · ${x.durationMs < 1000 ? `${x.durationMs}ms` : `${(x.durationMs / 1000).toFixed(1)}s`}`)] : [])] });
  }
  for (const m of r.sent) {
    const to = m.to === null ? [t(' to the outbox')] : m.to === r.actor ? [t(' to itself')] : [t(' to '), actor(m.to)];
    out.push({ slot: 'sent', parts: [
      code(m.kind), ...to, ...(m.via ? [t(' by '), code(m.via)] : []), ...(m.spawn ? [t(', spawning it')] : []),
      ...(m.deliverAt ? [t(`, due ${new Date(m.deliverAt).toLocaleTimeString('en-GB', { hour12: false })}`)] : []),
      ...quote(m.preview),
    ] });
  }
  for (const w of r.withdrawn ?? []) {
    out.push({ slot: 'withdrew', parts: [code(w.kind), t(` (seq ${w.seq})`), ...(w.fromStep !== undefined ? [t(', sent at '), stepRef(w.fromStep)] : []), ...quote(w.preview)] });
  }
  const state: RecordPart[] = [];
  const keys = r.changed ?? [];
  if (keys.length > 0) state.push(t('changed '), ...keys.flatMap((k, i) => (i === 0 ? [code(k)] : [t(', '), code(k)])));
  else if (r.stateChanged) state.push(t('changed'));
  for (const b of r.bound ?? []) state.push(t(state.length ? '; bound ' : 'bound '), code(b));
  for (const k of r.remembered ?? []) state.push(t(state.length ? '; remembered ' : 'remembered '), code(k));
  if (r.closed) state.push(t(state.length ? '; closed its actor' : 'closed its actor'));
  if (state.length > 0) out.push({ slot: 'state', parts: state });
  const notes = (r.notes ?? []).filter((n) => !PLAIN_NOTES.has(n));
  if (notes.length > 0) out.push({ slot: 'notes', parts: notes.flatMap((n, i) => (i === 0 ? [code(n)] : [t(', '), code(n)])) });
  return out;
}

/**
 * A held step's hold, read off the rows as served: its held mark (the call it
 * names, the actor that serves it, whether it waits on a person), the call by
 * that id on this row or another loaded one, and its answer where the call
 * says which step recorded it (S5's `result_step`) and that step's result.
 */
export function holdOf(r: LedgerStep, view: Pick<SessionLedgerRead, 'rows'>): Hold | undefined {
  const m = r.marks.find((x) => x.kind === 'held');
  if (!m) return undefined;
  const byId = (id?: string): LedgerCall | undefined => {
    if (!id) return undefined;
    for (const row of [r, ...view.rows]) {
      const c = callsOf(row).find((x) => x.callId === id);
      if (c) return c;
    }
    return undefined;
  };
  const c = byId(m.callId) ?? callsOf(r).find((x) => x.state === 'held' || x.open);
  const answeredAt = c?.resultStep;
  const answering = answeredAt !== undefined ? view.rows.find((x) => x.step === answeredAt) : undefined;
  const answer = answering?.results?.find((x) => x.callId === c?.callId)?.preview ?? c?.resultPreview;
  return {
    tool: c?.tool ?? 'a call', ...(c?.argsPreview ? { args: c.argsPreview } : {}), ...(m.servedBy ? { by: m.servedBy } : {}),
    person: /approv|person/.test(m.detail), open: m.open === true,
    ...(answeredAt !== undefined ? { answeredAt } : {}), ...(answer ? { answer } : {}),
  };
}
