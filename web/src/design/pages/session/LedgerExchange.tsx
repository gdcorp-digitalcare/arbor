/*
 * A step's calls as what was asked and what came back (the owner, 2026-11-10:
 * "for an LLM call or a tool call I must be able to see the request and the
 * response"): two panes a call, Request and Response, side by side where the
 * room allows (the step's page), stacked in the drawer.
 *
 *   a model call   Request: the system prompt (folded), the window of items
 *                  sent (the last few shown, the earlier behind a disclosure),
 *                  the tools offered (counted, their names on request).
 *                  Response: its text (Markdown), the tool calls it asked for
 *                  with their arguments, why it stopped, the tokens in, out and
 *                  cached, the cost, the latency, the model and its provider.
 *                  From the call's exchange (GET /v1/apps/{app}/sessions/{id}/exchanges/
 *                  {ref}); where the node kept none (its `exchanges` tunable is
 *                  off), the Request says so and how to turn it on, and the
 *                  Response is the step's entries as recorded.
 *   a tool call    Request: its arguments (and, for a call another actor
 *                  serves, the message sent to it). Response: its result, or
 *                  that it still waits and on whom; the step that recorded it.
 */
import { useState, type ReactNode } from 'react';
import { CodeList, Duration, Icon, JsonInput, Label, Markdown, Money, Text } from '../..';
import { ArrowRight, ChevronDown, ChevronRight } from '../../icons';
import { exchangeLoaders } from '../../data/ledger';
import { useView } from '../../data/useView';
import type { ExchangeItem, LedgerSentMessageRead, ModelCallRead, ModelExchange, RecordedCallRead } from '../../data/ledgerViews';
import { ViewFailed } from '../../console/ViewState';
import s from './LedgerExchange.module.css';

/**
 * A held call as the step that holds it tells it (LedgerRow.holdOf, off the
 * served rows): its tool and arguments, the actor that serves it, whether a
 * person must approve it, whether it still waits, and once answered the step
 * that recorded its result and that result in short.
 */
export interface Hold {
  tool: string;
  args?: string;
  by?: string;
  person: boolean;
  open: boolean;
  answeredAt?: number;
  answer?: string;
}

/** A read-only JSON value, as many lines as it has up to `lines` (ten by default). */
export function Json({ label, value, lines }: { label: string; value: unknown; lines?: number }) {
  const text = typeof value === 'string' ? value : JSON.stringify(value ?? null, null, 2);
  return <JsonInput label={label} value={text} onChange={() => {}} readOnly lines={lines ?? Math.min(10, Math.max(2, text.split('\n').length))} />;
}

/** Open and closed: a row that shows its content only when opened (nothing mounts while closed). */
export function Disclosure({ summary, children, meta, open: initial = false }: { summary: ReactNode; meta?: ReactNode; children: ReactNode; open?: boolean }) {
  const [open, setOpen] = useState(initial);
  return (
    <div className={s.disclosure}>
      <button type="button" className={s.toggle} aria-expanded={open} onClick={() => setOpen((o) => !o)}>
        <Icon icon={open ? ChevronDown : ChevronRight} size="sm" />
        <span className={s.toggleText}>{summary}</span>
        {meta}
      </button>
      {open && <div className={s.disclosed}>{children}</div>}
    </div>
  );
}

/** The two panes of one call. */
function Panes({ label, title, request, response }: { label: string; title: ReactNode; request: ReactNode; response: ReactNode }) {
  return (
    <section className={s.call} aria-label={label}>
      <div className={s.callTitle}>{title}</div>
      <div className={s.panes}>
        <div className={s.pane} role="group" aria-label="Request"><Label as="h3">Request</Label>{request}</div>
        <div className={s.pane} role="group" aria-label="Response"><Label as="h3">Response</Label>{response}</div>
      </div>
    </section>
  );
}

/** Long text, readable: Markdown for a model's words, wrapped plain text for anything else. */
function Words({ text, markdown }: { text: string; markdown?: boolean }) {
  if (markdown) return <div className={s.words}><Markdown source={text} from={5} /></div>;
  return <pre className={s.plain}>{text}</pre>;
}

const ROLE: Record<ExchangeItem['role'], string> = {
  system: 'system', user: 'user', assistant: 'the model', call: 'tool call', result: 'tool result', reasoning: 'reasoning', other: 'item',
};

function ItemLine({ it }: { it: ExchangeItem }) {
  const who = `${ROLE[it.role]}${it.name ? ` · ${it.name}` : ''}`;
  return (
    <li className={s.item} data-role={it.role}>
      {it.text || it.value === undefined
        ? <><Text size="xs" tone="tertiary" weight="medium">{who}</Text>{it.text && <Words text={it.text} markdown={it.role === 'assistant'} />}</>
        : <Json label={who} value={it.value} lines={Math.min(6, Math.max(2, JSON.stringify(it.value, null, 2).split('\n').length))} />}
    </li>
  );
}

/** How many of the window's newest items show before the disclosure. */
const NEWEST_ITEMS = 4;

function RequestOf({ x }: { x: ModelExchange }) {
  const earlier = x.items.slice(0, Math.max(0, x.items.length - NEWEST_ITEMS));
  const newest = x.items.slice(-NEWEST_ITEMS);
  return (
    <div className={s.stack}>
      {x.instructions && (
        <Disclosure summary={<Text size="sm" tone="secondary">System prompt · {x.instructions.length.toLocaleString('en')} characters</Text>}>
          <Words text={x.instructions} />
        </Disclosure>
      )}
      <Text size="xs" tone="tertiary">The window sent: {x.items.length} {x.items.length === 1 ? 'item' : 'items'}{earlier.length > 0 ? `, the last ${newest.length} shown` : ''}</Text>
      {earlier.length > 0 && (
        <Disclosure summary={<Text size="sm" tone="secondary">{earlier.length} earlier {earlier.length === 1 ? 'item' : 'items'}</Text>}>
          <ol className={s.items}>{earlier.map((it, i) => <ItemLine key={i} it={it} />)}</ol>
        </Disclosure>
      )}
      <ol className={s.items}>{newest.map((it, i) => <ItemLine key={i} it={it} />)}</ol>
      {x.tools.length > 0 && (
        <Disclosure summary={<Text size="sm" tone="secondary">{x.tools.length} {x.tools.length === 1 ? 'tool' : 'tools'} offered</Text>}>
          <CodeList label="Tools offered" items={x.tools.map((t) => t.name)} size="xs" />
        </Disclosure>
      )}
    </div>
  );
}

/** The response's facts in one line: why it stopped, tokens, cost, latency, model and provider. */
function Facts({ finish, tokens, cost, latency, model, provider }: {
  finish?: string; tokens?: { input: number; output: number; cached?: number }; cost?: number; latency?: number; model?: string; provider?: string;
}) {
  const parts: ReactNode[] = [];
  if (finish) parts.push(<>stopped: {finish}</>);
  if (tokens) parts.push(<>{tokens.input.toLocaleString('en')} tokens in{tokens.cached ? ` (${tokens.cached.toLocaleString('en')} cached)` : ''} · {tokens.output.toLocaleString('en')} out</>);
  if (cost !== undefined) parts.push(<Money micros={cost} size="xs" />);
  if (latency !== undefined) parts.push(<Duration ms={latency} size="xs" tone="tertiary" />);
  if (model) parts.push(<><Text size="xs" mono>{model}</Text>{provider ? ` via ${provider}` : ''}</>);
  return (
    <Text as="p" size="xs" tone="tertiary" tnum>
      {parts.map((p, i) => <span key={i}>{i > 0 && ' · '}{p}</span>)}
    </Text>
  );
}

function ToolCalls({ calls }: { calls: { name: string; arguments?: unknown }[] }) {
  if (calls.length === 0) return null;
  return (
    <div className={s.stack}>
      <Text size="xs" tone="tertiary">It asked for {calls.length === 1 ? 'a tool' : `${calls.length} tools`}:</Text>
      {calls.map((c, i) => (
        <div key={i} className={s.stack}>
          <Text size="sm" mono weight="medium">{c.name}</Text>
          {c.arguments !== undefined && <Json label={`${c.name}'s arguments`} value={c.arguments} lines={Math.min(8, Math.max(2, JSON.stringify(c.arguments, null, 2).split('\n').length))} />}
        </div>
      ))}
    </div>
  );
}

/** Why there is no request: the node kept no exchange for the call, and how to have it kept. */
export function NotKept() {
  return (
    <div className={s.notKept} role="note">
      <Text as="p" size="sm">The node did not keep this call&apos;s request: model exchanges are off where it ran, or the record could not be written.</Text>
      <Text as="p" size="xs" tone="secondary">
        To keep them, set the <code className={s.code}>exchanges</code> tunable to <code className={s.code}>artifacts</code> (Settings › Tunables, or <code className={s.code}>PUT /v1/admin/config/exchanges</code>; at boot, <code className={s.code}>--exchanges artifacts</code>). Model calls made after that keep their request and response.
      </Text>
    </div>
  );
}

/** A model call: its exchange's request and response when kept, else the step's own record of the response. */
export function ModelPanes({ app, session, m, index }: { app: string; session: string; m: ModelCallRead; index: number }) {
  const title = <Text size="sm" weight="medium">Model call{index > 0 ? ` ${index + 1}` : ''} <Text size="sm" tone="secondary" mono>{m.name}</Text></Text>;
  const recorded = (
    <div className={s.stack}>
      {m.text ? <Words text={m.text} markdown /> : <Text size="sm" tone="tertiary">{m.toolCalls?.length ? 'no words, only tool calls' : 'the step records no words of its answer'}</Text>}
      <ToolCalls calls={m.toolCalls ?? []} />
      <Facts {...(m.tokens ? { tokens: { input: m.tokens.input, output: m.tokens.output, ...(m.tokensCached ? { cached: m.tokensCached } : {}) } } : {})} cost={m.cost} {...(m.latency !== undefined ? { latency: m.latency } : {})} model={m.name} {...(m.provider ? { provider: m.provider } : {})} />
    </div>
  );
  if (!m.exchange) return <Panes label="Model call" title={title} request={<NotKept />} response={recorded} />;
  return <KeptPanes app={app} session={session} m={m} title={title} fallback={recorded} />;
}

function KeptPanes({ app, session, m, title, fallback }: { app: string; session: string; m: ModelCallRead; title: ReactNode; fallback: ReactNode }) {
  const q = useView(['session.ledger.exchange', app, session, m.exchange], exchangeLoaders(app, session, m.exchange!));
  if (q.isPending) return <Panes label="Model call" title={title} request={<Text size="sm" tone="tertiary">Reading the exchange…</Text>} response={fallback} />;
  if (q.isError) return <Panes label="Model call" title={title} request={<ViewFailed what="The call's exchange" error={q.error} source={q.source} />} response={fallback} />;
  const x = q.data;
  return (
    <Panes
      label="Model call"
      title={title}
      request={<RequestOf x={x} />}
      response={(
        <div className={s.stack}>
          {x.error && <Text as="p" size="sm" tone="bad">{x.error.reason} <Text size="xs" tone="tertiary" mono>{x.error.code}</Text></Text>}
          {x.response.text ? <Words text={x.response.text} markdown /> : <Text size="sm" tone="tertiary">{x.response.toolCalls.length > 0 ? 'no words, only tool calls' : 'no words'}</Text>}
          <ToolCalls calls={x.response.toolCalls} />
          <Facts
            {...(x.response.finishDetail ?? x.response.finish ? { finish: x.response.finishDetail ?? x.response.finish } : {})}
            {...(x.usage ? { tokens: { input: x.usage.input, output: x.usage.output, ...(x.usage.cacheRead ? { cached: x.usage.cacheRead } : {}) } } : {})}
            {...(x.cost !== undefined ? { cost: x.cost } : {})} {...(x.latency !== undefined ? { latency: x.latency } : {})}
            {...(x.model ? { model: x.model } : {})} {...(x.provider ? { provider: x.provider } : {})}
          />
          <Disclosure summary={<Text size="sm" tone="secondary">The exchange as recorded</Text>}>
            <Json label="The exchange as recorded" value={x.raw} lines={12} />
          </Disclosure>
        </div>
      )}
    />
  );
}

/** A tool call: its arguments (and the message that carried it to the actor serving it), its result or what it waits on. */
export function ToolPanes({ c, sent, onOpenStep, durationMs }: { c: RecordedCallRead; sent?: LedgerSentMessageRead; onOpenStep: (step: number) => void; durationMs?: number }) {
  const waiting = c.result === undefined;
  const by = c.held?.to ?? sent?.to ?? undefined;
  return (
    <Panes
      label="Tool call"
      title={<Text size="sm" weight="medium">Tool call <Text size="sm" mono>{c.tool}</Text></Text>}
      request={(
        <div className={s.stack}>
          {c.arguments !== undefined ? <Json label={`${c.tool}'s arguments`} value={c.arguments} /> : <Text size="sm" tone="tertiary">its arguments are not on this read</Text>}
          {sent && sent.to && <Text size="xs" tone="tertiary">sent as <Text size="xs" mono>{sent.kind}</Text> to {sent.to}</Text>}
        </div>
      )}
      response={(
        <div className={s.stack}>
          {waiting
            ? <Text size="sm" tone={c.open ? 'warn' : 'tertiary'}>{c.open ? `Waiting for its answer${by ? ` from ${by}` : ''}: it needs you (the Overview answers it).` : c.state === 'held' ? 'No result on this read: a later step records it.' : 'No result recorded.'}</Text>
            : <Json label={`${c.tool}'s result`} value={c.result} />}
          <Text as="p" size="xs" tone="tertiary" tnum>
            {c.state === 'failed' ? 'failed' : c.state === 'denied' ? 'denied' : waiting ? (c.open ? 'held' : '') : 'answered'}
            {by && !waiting ? ` by ${by}` : ''}
            {durationMs !== undefined && <> · <Duration ms={durationMs} size="xs" tone="tertiary" /></>}
            {c.attempts !== undefined && c.attempts > 1 ? ` · after ${c.attempts} attempts` : ''}
          </Text>
          {c.resultStep !== undefined && (
            <button type="button" className={s.stepLink} onClick={() => onOpenStep(c.resultStep!)}>
              recorded at step {c.resultStep} <Icon icon={ArrowRight} size="xs" />
            </button>
          )}
        </div>
      )}
    />
  );
}

/**
 * A held call, on the step that held it (the call itself is the model's, a
 * step before): Request, the message that carried it to the actor serving it
 * (or that a person must approve it); Response, its answer once given, with
 * the step that took it in.
 */
export function HoldPanes({ hold: h, sent, onOpenStep }: { hold: Hold; sent?: LedgerSentMessageRead; onOpenStep: (step: number) => void }) {
  return (
    <Panes
      label="Held call"
      title={<Text size="sm" weight="medium">Held call <Text size="sm" mono>{h.tool}</Text>{h.by ? <Text size="sm" tone="secondary"> · served by {h.by}</Text> : null}</Text>}
      request={(
        <div className={s.stack}>
          {h.args && <Text size="sm" mono>{h.args}</Text>}
          {sent?.to && <Text size="xs" tone="tertiary">sent as <Text size="xs" mono>{sent.kind}</Text> to {sent.to}</Text>}
          {sent?.payload !== undefined && <Json label={`${sent.kind}'s payload`} value={sent.payload} />}
          {h.person && <Text size="sm" tone="secondary">A person must approve it before it runs.</Text>}
        </div>
      )}
      response={(
        <div className={s.stack}>
          {h.answeredAt !== undefined ? (
            <>
              {h.answer ? <Words text={h.answer} /> : <Text size="sm" tone="tertiary">answered; its content is on the step that took it in</Text>}
              <button type="button" className={s.stepLink} onClick={() => onOpenStep(h.answeredAt!)}>
                its answer recorded at step {h.answeredAt} <Icon icon={ArrowRight} size="xs" />
              </button>
            </>
          ) : <Text size="sm" tone={h.open ? 'warn' : 'tertiary'}>{h.open ? (h.person ? 'Waiting for a person to approve it: it needs you (the Overview answers it).' : `Waiting for its answer${h.by ? ` from ${h.by}` : ''}.`) : 'No answer on the loaded steps.'}</Text>}
        </div>
      )}
    />
  );
}
