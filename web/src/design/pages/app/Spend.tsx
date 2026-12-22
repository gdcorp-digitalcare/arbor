/*
 * An app's Spend (docs/2026-11-07-design-console-pages.md §3.7.6): Account the app, the tuning
 * page. Question: where does this app's money go, which actor, which model,
 * which revision, and what does a session cost us? It reads one view, the app's
 * view/spend (docs/2026-11-08-design-console-views.md §4; data/spendViews.ts), over the chosen
 * window and cut.
 *
 *   head        the kit's PageHead: the eyebrow `App · Spend`, the title (the
 *               app's name), one fact line (the environment, the revision
 *               whose limits apply, the month so far), the page's intro. No
 *               figure (owner review, 2026-11-10): the strip sits right under it.
 *   the strip   the five windows with their changes, the window's choice (each
 *               card a button, the chosen one selected), then the burn rate.
 *   the cards   the unit economics (a session's median and p95, a turn), the
 *               quality line (what monitors, experiment runs, confirmations,
 *               benchmark runs and probes cost: in the total, marked), the cap
 *               tally (how often each line fired; sessions a cap ended or parked
 *               in the hazard's ink), and the limits in words, as latest's
 *               revision pins them: `app.budget`, `app.steps`, `app.caps`,
 *               `actor.*.caps` are revisioned keys with no environment home
 *               (2026-11-09-proposal-console-model.md §3.9's CODE note), so the block points at the
 *               revision's tree and each line's Change… at the draft's key,
 *               never the app's Settings.
 *   the chart   the dominant, the environment's instrument scoped to the app:
 *               spend over time by the cut (actor, the default; model; revision;
 *               ingress; partition; quality component), the prior span ghosted,
 *               past four lines the rest folded. The money to models and to
 *               tools under it.
 *   the tables  the cut's rows over the window (spend, share, change, and the
 *               causes beside it: tokens in and out, calls, the money per 1k
 *               tokens), the tools (calls, spend), the costly sessions (the ten
 *               dearest in the window, each with its revision, actors, steps and
 *               its cost per step as a small line, so one costly turn is told
 *               from a long grind; a cap's marked; each to its session).
 *
 * Not here (the card): other apps, the providers as such, the price sheet. No
 * verbs that mutate: a cap's change is a revision, so Change… leads to the
 * draft.
 *
 * Responsive (a container query on the page's root): 1440 and 1024 the strip
 * in a row or two, the cards under it; 768 as 1024, the chart at the full
 * width; 390 the strip is the chosen window and the rate, the chart gives way to
 * the cut's table, the tables drop their causes.
 */
import { EntityRef, ActorName, Card, CardGrid, Figure, Label, PageHead, Cyanotype, PageIntro, Panel, Segmented, Tag, Text, Title, type Lane } from '../..';
import { cn } from '../../cn';
import { formatMoney, formatNum, formatPercent, formatTokens } from '../../values/format';
import { useQueryState } from '../../console/query';
import { appSpendLoaders } from '../../data/spend';
import { useView } from '../../data/useView';
import { SPEND_CUTS, type AppSpendRead, type CapLine, type PinnedLimits, type SpendCut, type SpendWindow } from '../../data/spendViews';
import { href, routes } from '../../console/paths';
import { ViewFailed, ViewLoading } from '../../console/ViewState';
import { windowOf } from '../environment/Spend';
import { Change, ShareBar, Sparkline, SpendChart, WINDOW_WORD, WindowCard, changeWords } from '../spend/SpendParts';
import s from '../spend/Spend.module.css';

/** The cut by the query (`?cut=model`), actor when none or not one of the six. */
export function cutOf(v: string | null): SpendCut {
  return SPEND_CUTS.includes(v as SpendCut) ? (v as SpendCut) : 'actor';
}

const CUT_WORD: Record<SpendCut, string> = { actor: 'actor', model: 'model', revision: 'revision', ingress: 'ingress', partition: 'partition', quality: 'quality' };
const CUT_HEAD: Record<SpendCut, string> = { actor: 'By actor', model: 'By model', revision: 'By revision', ingress: 'By ingress', partition: 'By partition', quality: 'By quality component' };

export function AppSpend({ name }: { name: string }) {
  const q = useQueryState();
  const window = windowOf(q.get('window'));
  const cut = cutOf(q.get('cut'));
  const v = useView(['app.spend', name, window, cut], appSpendLoaders(name, window, cut));
  if (v.isPending) return <ViewLoading what="the app's spend" />;
  if (v.isError) return <ViewFailed what="The app's spend" error={v.error} source={v.source} />;
  return <AppSpendBody view={v.data} onWindow={(w) => q.set({ window: w }, { replace: true })} onCut={(c) => q.set({ cut: c }, { replace: true })} />;
}

export function AppSpendBody({ view, onWindow, onCut }: { view: AppSpendRead; onWindow: (w: SpendWindow) => void; onCut: (c: SpendCut) => void }) {
  const chosen = view.strip.find((t) => t.window === view.window)!;
  const windows = <Segmented label="Window" size="sm" value={view.window} onChange={(w) => onWindow(w as SpendWindow)} options={(['24h', '72h', '7d', '14d', '1m'] as SpendWindow[]).map((w) => ({ value: w, label: WINDOW_WORD[w] }))} />;
  const cuts = <Segmented label="Cut" size="sm" value={view.cut} onChange={(c) => onCut(c as SpendCut)} options={SPEND_CUTS.map((c) => ({ value: c, label: CUT_WORD[c] }))} />;
  return (
    <div className={s.page}>
      <Head view={view} />
      <Strip view={view} onWindow={onWindow} />
      <Tuning view={view} />
      <section className={cn(s.block, s.wideOnly)} aria-labelledby="spend-chart">
        <div className={s.blockHead}>
          <div className={s.blockHeadStart}>
            <Title level="section" id="spend-chart">Spend over time</Title>
            <Text size="sm" tone="tertiary">by {CUT_WORD[view.cut]}, the last {WINDOW_WORD[view.window]}</Text>
          </div>
          <span className={s.controls}>{cuts}{windows}</span>
        </div>
        <SpendChart chart={view.chart} window={view.window} label={`spend by ${CUT_WORD[view.cut]}`} />
        <span className={s.note}>
          <Text size="xs" tone="tertiary">of {formatMoney(chosen.spent)}:</Text>
          <Text size="xs" tone="secondary" tnum>{formatMoney(view.split.model)} to models</Text>
          <Text size="xs" tone="tertiary">·</Text>
          <Text size="xs" tone="secondary" tnum>{formatMoney(view.split.tool)} to tools</Text>
          {view.unpriced > 0 && <Text size="xs" tone="warn" weight="medium">· {view.unpriced} calls unpriced, so these figures are low</Text>}
          {view.truncated && <Text size="xs" tone="warn" weight="medium">· the read stopped short of every session, so these figures are partial</Text>}
        </span>
      </section>
      <div className={s.narrowOnly}><span className={s.controls}>{cuts}{windows}</span></div>
      <CutTable view={view} spent={chosen.spent} />
      <Tools view={view} />
      <Limits view={view} />
      <Costly view={view} />
    </div>
  );
}

/** The page's intro (docs/2026-11-07-design-console-pages.md §2, owner review 2026-11-10). */
export const INTRO = 'Where this app\'s money goes, by actor, model, revision or ingress, over the window you choose. Its limits come from the latest revision, so a change to one is a change to the app\'s draft.';

function Head({ view }: { view: AppSpendRead }) {
  return (
    <PageHead
      banner={<Cyanotype page="app.spend" />}
      eyebrow="App · Spend"
      title={view.head.name}
      facts={(
        <Text as="p" tone="secondary">
          <span className={s.parts}>
            <span className={s.partsIn}>
              <span>environment <Text tone="secondary" weight="medium">{view.head.environment}</Text></span>
              {view.limits.revision && <span>limits from <Text tone="secondary" weight="medium"><EntityRef kind="revision" app={view.head.name} id={view.limits.revision} weight="medium" /></Text></span>}
              <span>this month so far <Text tone="secondary" weight="medium">{formatMoney(view.rate.monthToDate)}</Text></span>
            </span>
          </span>
        </Text>
      )}
      intro={<PageIntro>{INTRO}</PageIntro>}
    />
  );
}

function Strip({ view, onWindow }: { view: AppSpendRead; onWindow: (w: SpendWindow) => void }) {
  const r = view.rate;
  const chosen = view.strip.find((t) => t.window === view.window)!;
  const rate = (
    <Panel surface="panel" padding="md" label="Burn rate">
      <div className={s.stat}>
        <Label>Burn rate</Label>
        <span className={s.line2}><Text size="lg" weight="heavy" tnum>{formatMoney(r.perHour)}</Text><Text size="sm" tone="secondary">an hour now</Text></span>
        <span className={s.line2}>
          <Text size="sm" tone="secondary">month projected</Text>
          <Text size="sm" weight="medium" tnum>{formatMoney(r.monthProjected)}</Text>
          <Text size="xs" tone="tertiary" tnum>last month {formatMoney(r.lastMonth)} · {changeWords(r.monthProjected, r.lastMonth)}</Text>
        </span>
      </div>
    </Panel>
  );
  return (
    <div>
      <div className={s.wideOnly}>
        <CardGrid label="Totals">
          {view.strip.map((t) => (
            <Card key={t.window}>
              <Panel surface="none" label={`Spend over ${WINDOW_WORD[t.window]}`}><WindowCard total={t} chosen={t.window === view.window} onChoose={onWindow} /></Panel>
            </Card>
          ))}
          <Card cols={2}>{rate}</Card>
        </CardGrid>
      </div>
      <div className={s.narrowOnly}>
        <CardGrid label="Totals at a phone's width">
          <Card><Panel surface="panel" padding="md" label={`Spend over ${WINDOW_WORD[chosen.window]}`}><WindowCard total={chosen} chosen /></Panel></Card>
          <Card cols={2}>{rate}</Card>
        </CardGrid>
      </div>
    </div>
  );
}

/* The cards: unit economics, the quality line, the cap tally, the limits. */

function Tuning({ view }: { view: AppSpendRead }) {
  const u = view.unit;
  const w = WINDOW_WORD[view.window];
  const chosen = view.strip.find((t) => t.window === view.window)!;
  // the node's quality spend is beside the total (its share of the two together); the mock's is in it
  const beside = view.quality.beside === true;
  const qBase = beside ? chosen.spent + view.quality.spent : chosen.spent;
  const qShare = qBase > 0 ? view.quality.spent / qBase : 0;
  const capped = view.capHits.sessions;
  const fired = view.capHits.lines.filter((l) => l.count > 0);
  return (
    <CardGrid label="Tuning">
      <Card cols={2}>
        <Panel surface="panel" padding="md" label="Per session">
          <div className={s.stat}>
            <Label>Per session</Label>
            <span className={s.line2}>
              <Text size="lg" weight="heavy" tnum>{formatMoney(u.median.value)}</Text><Text size="sm" tone="secondary">median</Text><Change value={u.median.value} prior={u.median.prior} />
            </span>
            <span className={s.line2}>
              <Text size="sm" weight="medium" tnum>{formatMoney(u.p95.value)}</Text><Text size="sm" tone="secondary">p95</Text><Change value={u.p95.value} prior={u.p95.prior} />
              <Text size="xs" tone="tertiary" tnum>over {formatNum(u.sessions.value)} sessions ended</Text>
            </span>
          </div>
        </Panel>
      </Card>
      <Card>
        <Panel surface="panel" padding="md" label="Per turn">
          <div className={s.stat}>
            <Figure size="sm" label="Per turn" value={formatMoney(u.perTurn.value)} sub="a turn" />
            <span className={s.line2}><Change value={u.perTurn.value} prior={u.perTurn.prior} /><Text size="xs" tone="tertiary" tnum>{formatNum(u.turns.value)} turns</Text></span>
          </div>
        </Panel>
      </Card>
      <Card>
        <Panel surface="panel" padding="md" label="Quality spend">
          <div className={s.stat}>
            <Figure size="sm" label="Quality" value={formatMoney(view.quality.spent)} sub={beside ? `${formatPercent(qShare)} of ${w} with it, beside the total` : `${formatPercent(qShare)} of ${w}, in it`} />
            <Change value={view.quality.spent} prior={view.quality.prior} />
          </div>
        </Panel>
      </Card>
      <Card>
        <Panel surface="panel" padding="md" label="Cap tally">
          <div className={s.stat}>
            <Figure size="sm" label="Capped" value={capped > 0 ? <span className={s.warnInk}>{capped}</span> : '0'} sub="ended by a cap" />
            <a className={cn(s.inlineLink, s.change)} href="#spend-limits">{fired.length === 0 ? 'no line reached' : `lines reached ${formatNum(fired.reduce((a, l) => a + l.count, 0))}×`}</a>
          </div>
        </Panel>
      </Card>
    </CardGrid>
  );
}

const COUNTER: Record<string, string> = { cost_micros: 'cost', tokens_in: 'tokens in', tokens_out: 'tokens out', steps: 'steps', model_calls: 'model calls', tool_calls: 'tool calls' };
const ACTION: Record<CapLine['action'], string> = { notify: 'notify', tell: 'tell the actor', refuse: 'refuse new work', stop: 'stop' };

/** A counter's sum in its own unit: money, tokens, or a count. */
const amountOf = (counter: string, at: number) => (counter === 'cost_micros' ? formatMoney(at) : counter.startsWith('tokens') ? formatTokens(at) : formatNum(at));

/** Whose sum a cap line holds, in words. */
const scopeOf = (c: CapLine) => (c.scope === 'session' ? "a session's" : c.scope === 'subtree' ? "a root's subtree's" : c.actor ? `${c.actor}'s` : "an actor's");

/** A cap line in words: `a session's cost: notify at $0.0800`. */
export function capWords(c: CapLine): string {
  return `${scopeOf(c)} ${COUNTER[c.counter] ?? c.counter}: ${ACTION[c.action]} at ${amountOf(c.counter, c.at)}`;
}

/** A setting latest leaves unset: the node's default applies. */
const DEFAULT = 'the default';

/** The budget and steps in one line, as the brief writes it: `session cap $0.1000 · conserve at 80% · wrap up at 95% · on exhausted: finish · steps cap 2000`. */
export function limitsLine(l: PinnedLimits): string {
  const b = l.budget ?? {};
  const pool = b.sessionMicros ?? 0;
  const cap = l.steps?.cap ?? 0;
  return [
    pool > 0 ? `session cap ${formatMoney(pool)}` : 'no session cap',
    `conserve at ${b.softPct !== undefined ? `${b.softPct}%` : DEFAULT}`,
    `wrap up at ${b.wrapPct !== undefined ? `${b.wrapPct}%` : DEFAULT}`,
    `on exhausted: ${b.onExhausted ?? DEFAULT}`,
    cap > 0 ? `steps cap ${formatNum(cap)}` : 'no steps cap',
  ].join(' · ');
}

/**
 * The limits in words, a line each with its Change… to the draft's key; the
 * head's link to the revision's tree. The fired count beside a cap line.
 */
function Limits({ view }: { view: AppSpendRead }) {
  const l = view.limits;
  const b = l.budget ?? {};
  const pool = b.sessionMicros ?? 0;
  const steps = l.steps?.cap ?? 0;
  const app = view.head.name;
  const tree = l.revision ? href(`${routes.appPage(app, 'revisions')}/${encodeURIComponent(l.revision)}?key=app.budget.session_micros`) : undefined;
  const change = (key: string) => href(`${routes.appPage(app, 'revisions')}/draft?key=${encodeURIComponent(key)}`);
  const pct = (p: number) => (pool > 0 ? ` (${formatMoney(Math.round((pool * p) / 100))})` : '');
  const fired = (c: CapLine) => view.capHits.lines.find((h) => h.key === c.key && h.counter === c.counter && h.at === c.at && (h.action === undefined || h.action === c.action))?.count ?? 0;
  const rows: { key: string; words: string; extra?: string; count?: number }[] = [
    { key: 'app.budget.session_micros', words: pool > 0 ? `a session may spend ${formatMoney(pool)}` : 'a session has no pool' },
    { key: 'app.budget.soft_pct', words: b.softPct !== undefined ? `it conserves from ${b.softPct}%${pct(b.softPct)}` : 'it conserves from the default share' },
    { key: 'app.budget.wrap_pct', words: b.wrapPct !== undefined ? `it wraps up from ${b.wrapPct}%${pct(b.wrapPct)}` : 'it wraps up from the default share' },
    { key: 'app.budget.on_exhausted', words: b.onExhausted === 'refuse' ? 'once spent, new messages are refused' : `once spent, a turn already talking to a person may finish${b.onExhausted ? '' : ' (the default)'}` },
    { key: 'app.steps.cap', words: steps > 0 ? `the entry root is told at ${formatNum(steps)} steps${l.steps?.grace !== undefined ? `, the actors held ${formatNum(l.steps.grace)} after` : ''}` : 'no steps cap' },
    ...l.caps.map((c) => ({ key: c.key, words: capWords(c), count: fired(c) })),
  ];
  return (
    <section className={s.block} aria-labelledby="spend-limits">
      <div className={s.blockHead}>
        <div className={s.blockHeadStart}>
          <Title level="section" id="spend-limits">Limits</Title>
          <Text size="sm" tone="tertiary">{l.revision ? `as ${l.revision} pins them; a change is a revision` : 'no revision is latest yet; a change is a revision'}</Text>
        </div>
        {tree && <a className={s.link} href={tree}>{l.revision}'s tree</a>}
      </div>
      <Text size="sm" weight="medium">{limitsLine(l)}</Text>
      <ul className={s.limits} aria-label="Limits in words">
        {rows.map((r, i) => (
          <li key={`${r.key}:${i}`} className={s.limit} data-key={r.key}>
            <span className={s.line2}>
              <Text size="sm" tone="secondary">{r.words}</Text>
              {r.count !== undefined && r.count > 0 && <Text size="xs" tone="warn" weight="medium" tnum>reached {r.count}×</Text>}
            </span>
            <a className={cn(s.inlineLink, s.change)} href={change(r.key)} aria-label={`Change ${r.key} in the draft`}>Change…</a>
          </li>
        ))}
      </ul>
    </section>
  );
}

/* The tables. */

function CutTable({ view, spent: total }: { view: AppSpendRead; spent: number }) {
  // the node's quality components are beside the total: each one's share is of the two together
  const spent = view.cut === 'quality' && view.quality.beside ? total + view.quality.spent : total;
  return (
    <section className={s.block} aria-labelledby="spend-cut">
      <div className={s.blockHeadStart}>
        <Title level="section" id="spend-cut">{CUT_HEAD[view.cut]}</Title>
        <Text size="sm" tone="tertiary">the last {WINDOW_WORD[view.window]}, with the causes</Text>
      </div>
      <ul className={cn(s.table, s.tCut)} aria-label={`Spend ${CUT_HEAD[view.cut].toLowerCase()}`}>
        <li className={cn(s.row, s.headRow)} aria-hidden="true">
          <Text size="xs" tone="tertiary">{CUT_WORD[view.cut]}</Text>
          <span className={s.num}><Text size="xs" tone="tertiary">spend</Text></span>
          <span className={s.cause}><Text size="xs" tone="tertiary">share</Text></span>
          <span className={s.num}><Text size="xs" tone="tertiary">change</Text></span>
          <span className={cn(s.num, s.cause)}><Text size="xs" tone="tertiary">tokens in / out</Text></span>
          <span className={cn(s.num, s.cause)}><Text size="xs" tone="tertiary">calls</Text></span>
          <span className={cn(s.num, s.cause)}><Text size="xs" tone="tertiary">per 1M tokens</Text></span>
        </li>
        {view.rows.map((r) => {
          const share = spent > 0 ? r.spent / spent : 0;
          const tokens = r.tokensIn + r.tokensOut;
          return (
            <li key={r.key} className={s.row} data-key={r.key}>
              <span className={s.nameCell}>
                {view.cut === 'actor' ? <ActorName name={r.label} lane={r.lane as Lane | undefined} /> : <Text size="sm" weight="medium" mono={view.cut === 'model' || view.cut === 'revision'}>{r.label}</Text>}
              </span>
              <span className={s.num}><Text size="sm" tnum>{formatMoney(r.spent)}</Text></span>
              <span className={cn(s.mid, s.cause)}><ShareBar share={share} lane={r.lane} label={`${formatPercent(share)} of the app's spend`} /></span>
              <span className={s.num}><Change value={r.spent} prior={r.prior} size="sm" /></span>
              <span className={cn(s.num, s.cause)}><Text size="sm" tone="secondary" tnum>{tokens > 0 ? `${formatTokens(r.tokensIn)} / ${formatTokens(r.tokensOut)}` : '—'}</Text></span>
              <span className={cn(s.num, s.cause)}><Text size="sm" tone="secondary" tnum>{r.calls > 0 ? formatNum(r.calls) : '—'}</Text></span>
              <span className={cn(s.num, s.cause)}><Text size="sm" tone="secondary" tnum>{tokens > 0 ? formatMoney(Math.round((r.spent * 1_000_000) / tokens)) : '—'}</Text></span>
            </li>
          );
        })}
      </ul>
    </section>
  );
}

function Tools({ view }: { view: AppSpendRead }) {
  if (view.tools.length === 0) return null;
  return (
    <section className={s.block} aria-labelledby="spend-tools">
      <div className={s.blockHeadStart}>
        <Title level="section" id="spend-tools">Tools</Title>
        <Text size="sm" tone="tertiary">{formatMoney(view.split.tool)} of the window, by tool</Text>
      </div>
      <ul className={cn(s.table, s.tTools)} aria-label="Spend by tool">
        <li className={cn(s.row, s.headRow)} aria-hidden="true">
          <Text size="xs" tone="tertiary">tool</Text>
          <span className={s.num}><Text size="xs" tone="tertiary">spend</Text></span>
          <span className={s.num}><Text size="xs" tone="tertiary">calls</Text></span>
        </li>
        {view.tools.map((t) => (
          <li key={t.name} className={s.row}>
            <Text size="sm" mono>{t.name}</Text>
            <span className={s.num}><Text size="sm" tnum>{formatMoney(t.spent)}</Text></span>
            <span className={s.num}><Text size="sm" tone="secondary" tnum>{formatNum(t.calls)}</Text></span>
          </li>
        ))}
      </ul>
    </section>
  );
}

function Costly({ view }: { view: AppSpendRead }) {
  return (
    <section className={s.block} aria-labelledby="spend-costly">
      <div className={s.blockHeadStart}>
        <Title level="section" id="spend-costly">Costly sessions</Title>
        <Text size="sm" tone="tertiary">the {view.top.length} dearest in the last {WINDOW_WORD[view.window]}{view.capHits.sessions > 0 ? ` · ${view.capHits.sessions} ended by a cap` : ''}</Text>
      </div>
      {view.top.length === 0 ? <Text tone="tertiary">no session in the window</Text> : (
        <ul className={cn(s.table, s.tTop)} aria-label="Costly sessions">
          <li className={cn(s.row, s.headRow)} aria-hidden="true">
            <Text size="xs" tone="tertiary">session</Text>
            <span className={cn(s.num, s.cause)}><Text size="xs" tone="tertiary">revision</Text></span>
            <span className={cn(s.num, s.cause)}><Text size="xs" tone="tertiary">actors</Text></span>
            <span className={s.num}><Text size="xs" tone="tertiary">steps</Text></span>
            <span className={s.num}><Text size="xs" tone="tertiary">spend</Text></span>
            <span className={s.cause}><Text size="xs" tone="tertiary">per step</Text></span>
          </li>
          {view.top.map((t) => (
            <li key={t.id} className={s.row} data-capped={t.capped || undefined}>
              <span className={s.nameCell}>
                <a className={s.link} href={href(routes.session(view.head.name, t.id))}>{t.label ?? t.id}</a>
                {t.capped && <Tag tone="warn">capped</Tag>}
                {t.live && !t.capped && <Text size="xs" tone="tertiary">live</Text>}
              </span>
              <span className={cn(s.num, s.cause)}><Text size="sm" tone="secondary"><EntityRef kind="revision" app={view.head.name} id={t.revision} /></Text></span>
              <span className={cn(s.num, s.cause)}><Text size="sm" tone="secondary" tnum>{t.actors}</Text></span>
              <span className={s.num}><Text size="sm" tone="secondary" tnum>{formatNum(t.steps)}</Text></span>
              <span className={s.num}><Text size="sm" tone={t.capped ? 'warn' : 'primary'} weight={t.capped ? 'medium' : 'normal'} tnum>{formatMoney(t.spent)}</Text></span>
              <span className={cn(s.mid, s.cause)}><Sparkline values={t.perStep} label={`${t.label ?? t.id}'s cost per step, ${t.perStep.length} groups of steps`} /></span>
            </li>
          ))}
        </ul>
      )}
    </section>
  );
}

