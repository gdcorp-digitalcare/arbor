/*
 * A session's Topology (docs/2026-11-07-design-console-pages.md §3.8.4): how is this session
 * wired, and what is each actor doing? It reads one view, view/topology
 * (docs/2026-11-08-design-console-views.md §5; its type in data/topologyViews.ts), from the
 * current source.
 *
 * On the Overview's template (Overview.tsx), as a child page of the session:
 *
 *   head            tier 1. The session's, the same on every page of it
 *                   (SessionHead.tsx): the eyebrow naming the page (`Session ·
 *                   Topology`), the name, the id tag, the state; the fact line,
 *                   the labels; no action bar (the page has no verbs of its own
 *                   yet, and the lifecycle verbs are the Overview's); the page's
 *                   cyanotype plate at the right (a branching Chordaria;
 *                   decorative). Its facts come from this view's head.
 *   tally           a quiet line directly above the graph, left-aligned, in the
 *                   tertiary ink: the actor tally
 *                   (the Overview's Topology block's line, in its words, with the
 *                   roots after the actors: tree.ts). The tally is the page's
 *                   counts; there is no card row (the owner, 2026-11-09: it said
 *                   nothing the tally does not, but spend, which is the table's).
 *   dominant        the graph (graph/TopologyGraph.tsx, from the view by
 *                   graph/fromView.ts): the actors as boxes, a child under its
 *                   parent, the ingress above the root it addresses, the
 *                   subscriber in the right rail; the parent edges, the peer
 *                   binding and the subscription, the messages a minute on
 *                   each; pan, zoom, fit, a hover card per node and edge. Live:
 *                   a tick redraws the overlay in place. A node's click opens
 *                   its drawer, as a row's does. Siblings of one definition
 *                   at rest draw as one group (`case × 8`, graph/group.ts), a
 *                   click opening it in place (?open=, its key; more than six
 *                   wrap into rows); a peer binding is a line on its binder's
 *                   box, drawn whole on hover. Full width, --figure-graph
 *                   tall.
 *   the tree        the full table, a row an actor in the tree's reading order
 *                   (trouble is a coloured state, never a row sorted to the top):
 *                   the kind mark, the branch and the name (a link to the actor's
 *                   page), the state (a pending or spent retry in its place:
 *                   values/Retry) with what the agent says it is doing under
 *                   it (else the kernel's turn or wait) and the needs-me mark
 *                   on a held or failed actor, own and inclusive spend, steps,
 *                   inbox and outbox, the last step and when. Ruled between rows.
 *                   At its foot the totals row, over the stronger rule at medium
 *                   weight: `Session`, own summed, the session's spend with its
 *                   cap after it in the tertiary ink (the cap a reminder, beside
 *                   the spend), steps, inbox and outbox summed, the session's
 *                   last step and when. Then the edges the nesting does not draw (peer bindings,
 *                   subscriptions), a line each: the graph's legend in words.
 *   peek            a row or a node opens the actor's drawer (?peek=actor:<name>):
 *                   its above-the-fold (kind and name, state, a retry's cause,
 *                   what it says of itself (Says: its status line, task, phase,
 *                   what it waits on, what its inbox refused), spend, steps,
 *                   calls, tokens, inbox and outbox, its last five steps) and
 *                   Open page, to the actor's page (Actor.tsx). The drawer's
 *                   body and the row's state parts are the actor's shared
 *                   parts (ActorPeek.tsx), which the page reads too.
 *
 * No verbs: an actor's are on its page, the session's on the Overview. The
 * graph's zoom and fit are the view's, not verbs.
 *
 * Responsive (a container query on the page's root):
 *   1440  the plate right of the head, the graph --figure-graph tall, the
 *         table's eight columns
 *   1024  the plate narrower; the graph --figure-graph-sm, fitted to the
 *         width
 *   768   as 1024; the rail a drawer and the plate gone
 *   390   the graph gives way to the tree (too narrow to read a box); the
 *         table keeps the name and the state, its trailing columns folded into
 *         a line of counts under them
 */
import { useMemo, type KeyboardEvent } from 'react';
import { ActorName, Drawer, EntityRef, KindMark, Label, Money, Text, TreeBranch } from '../..';
import { formatMoney, sessionName } from '../../values/format';
import { useQueryState } from '../../console/query';
import { topologyLoaders } from '../../data/topology';
import { useView } from '../../data/useView';
import type { SessionTopologyView, TopologyActor, TopologyEdge } from '../../data/topologyViews';
import { ViewFailed, ViewLoading } from '../../console/ViewState';
import { graphOf } from '../../graph/fromView';
import { collapseRepeats } from '../../graph/group';
import { TopologyGraph } from '../../graph/TopologyGraph';
import { SessionHead } from './SessionHead';
import { ActorPeek, ActorState, LastStep, NeedsMark, PrincipalMark, lineOf } from './ActorPeek';
import { inTreeOrder, tallyLine } from './tree';
import s from './Topology.module.css';

export function Topology({ app, id }: { app: string; id: string }) {
  const q = useView(['session.topology', app, id], topologyLoaders(app, id));
  if (q.isPending) return <ViewLoading what="the session's topology" />;
  if (q.isError) return <ViewFailed what="The session's topology" error={q.error} source={q.source} />;
  return <TopologyBody view={q.data} />;
}

const PEEK = 'peek';
const PEEK_ACTOR = 'actor:';
const OPEN = 'open';

export function TopologyBody({ view }: { view: SessionTopologyView }) {
  const q = useQueryState();
  const peek = q.get(PEEK);
  const peeked = peek?.startsWith(PEEK_ACTOR) ? view.actors.find((a) => a.name === peek.slice(PEEK_ACTOR.length)) : undefined;
  const id = view.head.id;
  const onPeek = (name: string) => q.set({ [PEEK]: `${PEEK_ACTOR}${name}` });
  // the graph's opened groups, by key, in the query so a view of them can be linked to
  const openParam = q.get(OPEN) ?? '';
  const open = useMemo(() => new Set(openParam.split(',').filter(Boolean)), [openParam]);
  const onToggleGroup = (key: string) => {
    const next = new Set(open);
    if (!next.delete(key)) next.add(key);
    if (next.size) q.set({ [OPEN]: [...next].join(',') });
    else q.close(OPEN);
  };
  return (
    <div className={s.page}>
      {/* the session's head, as on every page of the session, the eyebrow naming the page; the page's own verbs would go in `actions` (an ActionBar): it has none yet, so no bar */}
      <SessionHead head={view.head} labels={view.labels} page="Topology" plate="session.topology" />
      <section className={s.dominant} aria-label="Topology">
        <Text size="sm" tone="tertiary" tnum>{tallyLine(view.actors, { roots: true })}</Text>
        <Graph view={view} onPeek={onPeek} open={open} onToggleGroup={onToggleGroup} />
      </section>
      <Tree view={view} onPeek={onPeek} />
      <Edges view={view} />
      <Drawer open={peeked !== undefined} onClose={() => q.close(PEEK)}>
        {peeked && <ActorPeek app={view.head.app} session={id} actor={peeked} now={view.asOf} />}
      </Drawer>
    </div>
  );
}

/* The dominant: the graph at the content width. */

function Graph({ view, onPeek, open, onToggleGroup }: { view: SessionTopologyView; onPeek: (name: string) => void; open: ReadonlySet<string>; onToggleGroup: (key: string) => void }) {
  // repeated siblings at rest drawn as one group, but those the operator opened
  const graph = useMemo(() => collapseRepeats(graphOf(view), open), [view, open]);
  return (
    <div className={s.graph}>
      <TopologyGraph graph={graph} label={`${sessionName(view.head)}'s actors and the edges between them`} onNodeClick={(n) => onPeek(n.id)} onToggleGroup={onToggleGroup} />
    </div>
  );
}

/* The tree: the full table, a row an actor; a row peeks, its name drills. */

function Tree({ view, onPeek }: { view: SessionTopologyView; onPeek: (name: string) => void }) {
  const id = view.head.id;
  const rows = inTreeOrder(view.actors);
  const peekOnKey = (name: string) => (e: KeyboardEvent<HTMLLIElement>) => {
    if (e.target !== e.currentTarget) return;
    if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); onPeek(name); }
  };
  return (
    <section className={s.treeBlock} aria-label="The tree">
      <ul className={s.tree}>
        <li className={s.columns} aria-hidden="true">
          <Label>Actor</Label>
          <Label>State</Label>
          <span className={s.end}><Label>Own</Label></span>
          <span className={s.end}><Label>Inclusive</Label></span>
          <span className={s.end}><Label>Steps</Label></span>
          <span className={s.end}><Label>In</Label></span>
          <span className={s.end}><Label>Out</Label></span>
          <span className={s.end}><Label>Last step</Label></span>
        </li>
        {rows.map(({ node: a, depth, last, ancestors }) => (
          <li
            key={a.name}
            className={s.node}
            data-tone={a.tone}
            tabIndex={0}
            data-actor={a.name}
            onClick={(e) => { if (!(e.target as HTMLElement).closest('a')) onPeek(a.name); }}
            onKeyDown={peekOnKey(a.name)}
          >
            <span className={s.nodeName}>
              {depth > 0 && <TreeBranch ancestors={ancestors} last={last} />}
              <KindMark kind={a.kind} instanced={a.instanced} />
              <EntityRef kind="actor" app={view.head.app} session={id} id={a.name}><ActorName name={a.name} lane={a.lane} /></EntityRef>
              <PrincipalMark principal={a.principal} />
            </span>
            <span className={s.nodeState}>
              <span className={s.stateLine}>
                <ActorState actor={a} now={view.asOf} size="sm" />
                {a.needs && <NeedsMark needs={a.needs} />}
              </span>
              {/* the agent's own status line where it says one, else the kernel's (its turn, what it waits on) */}
              {lineOf(a) && <Text size="xs" tone="tertiary" truncate>{lineOf(a)}</Text>}
            </span>
            <span className={s.cell}><Money micros={a.own} /></span>
            <span className={s.cell}><Money micros={a.inclusive} /></span>
            <span className={s.cell}><Text tnum>{a.steps}</Text></span>
            {/* the node's view does not read the inbox's waiting count: a dash, never a zero it did not count */}
            <span className={s.cell}>{a.inbox !== undefined ? <Text tnum tone={a.inbox > 0 ? 'primary' : 'tertiary'}>{a.inbox}</Text> : <Text tone="tertiary">—</Text>}</span>
            {/* the outbox counts the tail's messages: an actor with steps and none there sent nothing the view reads, not nothing at all */}
            <span className={s.cell}>{a.outbox !== undefined ? <Text tnum tone={a.outbox > 0 ? 'primary' : 'tertiary'}>{a.outbox}</Text> : <span title={a.steps > 0 ? 'not counted: its steps are older than the newest steps this view reads' : undefined}><Text tone="tertiary">—</Text></span>}</span>
            <span className={s.cell}><LastStep actor={a} now={view.asOf} /></span>
            {/* at 390 the trailing columns fold into this line (the stylesheet shows one or the other) */}
            <span className={s.counts}>
              <Text size="xs" tone="tertiary" tnum>
                {formatMoney(a.inclusive)} · {a.steps} {a.steps === 1 ? 'step' : 'steps'} · in {a.inbox ?? '—'} · out {a.outbox ?? '—'}
                {a.lastStep !== undefined ? ` · step ${a.lastStep}` : ''}
              </Text>
            </span>
          </li>
        ))}
        <Totals view={view} />
      </ul>
    </section>
  );
}

/**
 * The tree's foot: the session's totals over the stronger rule, at medium
 * weight. Own, steps, inbox and outbox are the rows' sums; inclusive is the
 * session's spend with its cap after it (the cap a reminder, beside the
 * spend); the last step is the session's latest. The tree is a list grid,
 * not a table, so the foot is its last row (data-totals) rather than a tfoot.
 */
function Totals({ view }: { view: SessionTopologyView }) {
  const sum = (f: (a: TopologyActor) => number) => view.actors.reduce((t, a) => t + f(a), 0);
  const latest = view.actors.reduce<TopologyActor | undefined>((m, a) => (a.lastStep !== undefined && (m?.lastStep === undefined || a.lastStep > m.lastStep) ? a : m), undefined);
  const steps = sum((a) => a.steps);
  const inboxes = view.actors.some((a) => a.inbox !== undefined);
  const outboxes = view.actors.some((a) => a.outbox !== undefined);
  return (
    <li className={s.totals} data-totals aria-label="Session totals">
      <span className={s.nodeName}><Text weight="medium">Session</Text></span>
      <span />
      <span className={s.cell}><Money micros={sum((a) => a.own)} emphasis="medium" /></span>
      <span className={s.cell}><Money micros={view.spend.spent} cap={view.spend.cap} emphasis="medium" /></span>
      <span className={s.cell}><Text tnum weight="medium">{steps}</Text></span>
      <span className={s.cell}>{inboxes ? <Text tnum weight="medium">{sum((a) => a.inbox ?? 0)}</Text> : <Text tone="tertiary">—</Text>}</span>
      <span className={s.cell}>{outboxes ? <Text tnum weight="medium">{sum((a) => a.outbox ?? 0)}</Text> : <Text tone="tertiary">—</Text>}</span>
      <span className={s.cell}>{latest ? <LastStep actor={latest} now={view.asOf} /> : <Text size="xs" tone="tertiary">no steps</Text>}</span>
      <span className={s.counts}>
        <Text size="xs" tone="tertiary" tnum>
          {formatMoney(view.spend.spent)}{view.spend.cap !== undefined ? ` of ${formatMoney(view.spend.cap)}` : ''} · {steps} {steps === 1 ? 'step' : 'steps'} {inboxes && ` · in ${sum((a) => a.inbox ?? 0)}`}{outboxes && ` · out ${sum((a) => a.outbox ?? 0)}`}
        </Text>
      </span>
    </li>
  );
}

/* The edges the nesting does not draw, a line each; the legend says what each kind is. */

const EDGE_WORD: Record<TopologyEdge['kind'], string> = { peer: 'peer binding', subscription: 'subscribes to' };

function Edges({ view }: { view: SessionTopologyView }) {
  const lane = (name: string) => view.actors.find((a) => a.name === name)?.lane;
  return (
    <section className={s.edges} aria-labelledby="topology-edges">
      <div className={s.edgesHead}>
        <Label as="h2" id="topology-edges">Edges</Label>
        <Text size="xs" tone="tertiary">children nest in the tree; a peer binding names a root by its definition (@root:&lt;def&gt;); a subscription reads another&apos;s stream</Text>
      </div>
      {view.edges.length === 0 ? <Text tone="tertiary">none beyond the tree</Text> : (
        <ul className={s.edgeList}>
          {view.edges.map((e) => (
            <li key={`${e.kind}:${e.from}:${e.to}`} className={s.edge}>
              <ActorName name={e.from} lane={lane(e.from)} />
              <Text tone="tertiary">→</Text>
              <ActorName name={e.to} lane={lane(e.to)} />
              <Text size="xs" tone="secondary">{EDGE_WORD[e.kind]}</Text>
              <Text size="xs" tone="tertiary" mono>{e.via}</Text>
            </li>
          ))}
        </ul>
      )}
    </section>
  );
}

