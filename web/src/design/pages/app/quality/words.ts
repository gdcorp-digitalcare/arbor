// The Quality pages' sentences, written from structure (docs/2026-11-08-design-console-views.md
// §1, "plain-words sources"): an eval's matcher, judgements and grade rule, a
// monitor's policy. Generated, never authored, so a sentence can never drift
// from what runs (the eval card's third argument); the author's note says why,
// these say what. And the section's explanations, one line each in layman's
// terms (the owner's rule for Quality: twice the explanation, every concept
// explained where it first appears).
import { formatMoney } from '../../../values/format';
import type {
  Check, EvalDefinition, JudgeContext, JudgedWindow, MeanN, MonitorFilter, Monitor, QualityComponent, Trigger, When,
} from '../../../data/qualityViews';

/** `a`, `a and b`, `a, b and c`. */
export function listWords(xs: readonly string[]): string {
  if (xs.length <= 1) return xs[0] ?? '';
  return `${xs.slice(0, -1).join(', ')} and ${xs[xs.length - 1]}`;
}

/** A duration in the shortest plain form: `24h`, `2h`, `90m`, `1d 6h`. */
export function durationWords(ms: number): string {
  const m = Math.round(ms / 60_000);
  if (m < 60 || m % 60 !== 0) return `${m}m`;
  const h = m / 60;
  if (h <= 48) return `${h}h`;
  return h % 24 === 0 ? `${h / 24}d` : `${Math.floor(h / 24)}d ${h % 24}h`;
}

/** The matcher's condition, short (the matrix row's words): `lookup_order is called`, `triage runs`. */
export function whenWords(w: When): string {
  switch (w.kind) {
    case 'actor_ran': return `${w.actor} runs`;
    case 'tool_called': return `${w.tool} is called`;
    case 'message_arrived': return `a ${w.message} arrives at ${w.root}`;
    case 'cap_fired': return w.cap ? `the ${w.cap} cap fires` : 'a cap fires';
    case 'session_closed': return 'the session closes';
    case 'label_set': return w.value !== undefined ? `${w.key} is set to ${w.value}` : `${w.key} is set`;
    case 'and': return w.of.map(whenWords).join(' and ');
    case 'or': return w.of.map(whenWords).join(' or ');
    case 'not': return notWords(w.of);
  }
}

function notWords(w: When): string {
  switch (w.kind) {
    case 'actor_ran': return `${w.actor} does not run`;
    case 'tool_called': return `${w.tool} is not called`;
    case 'session_closed': return 'the session has not closed';
    case 'label_set': return w.value !== undefined ? `${w.key} is not ${w.value}` : `${w.key} is not set`;
    default: return `not (${whenWords(w)})`;
  }
}

/** The first plain condition in a compound one: the one whose slice is the natural window. */
function firstLeaf(w: When): When {
  if (w.kind === 'and' || w.kind === 'or') return firstLeaf(w.of[0]!);
  if (w.kind === 'not') return w;
  return w;
}

/** The window in words: the part that gets judged. */
export function windowWords(win: JudgedWindow, when: When): string {
  switch (win.kind) {
    case 'subtree': return "its turn and its children's, until the parent's next step";
    case 'steps': return `the next ${win.n} steps`;
    case 'to_close': return "from there to the session's close";
    case 'natural': {
      const leaf = firstLeaf(when);
      switch (leaf.kind) {
        case 'actor_ran': return 'its turn';
        case 'tool_called': return 'the call and the step that used its answer';
        case 'message_arrived': return 'the turn it woke';
        case 'cap_fired': return 'the step where it fired';
        case 'session_closed': return 'the whole conversation';
        case 'label_set': return 'the step that set it';
        default: return 'the step it matched';
      }
    }
  }
}

/** The context in words: what the judge reads around the window. */
export function contextWords(c: JudgeContext): string {
  switch (c.kind) {
    case 'before': return 'everything before it';
    case 'last_turns': return `the last ${c.n} turns before it`;
    case 'actor_only': return "that actor's own turns only";
  }
}

/** The matcher on one line (the eval's head): `when triage runs · window: its turn … · context: everything before it`. */
export function matcherLine(def: EvalDefinition): string {
  const m = def.matcher;
  return [`when ${whenWords(m.when)}`, `window: ${windowWords(m.window, m.when)}`, `context: ${contextWords(m.context)}`, ...(m.once ? ['once a session'] : [])].join(' · ');
}

export function checkWords(c: Check): string {
  switch (c.kind) {
    case 'tool_args': return `${c.tool} is called with ${c.arg} as ${c.is}`;
    case 'state': return `the state's ${c.key} is ${c.is}`;
    case 'outbox': return `the reply ${c.says}`;
    case 'cost': return `the window costs under ${formatMoney(c.underMicros)}`;
    case 'named': return c.says;
  }
}

/** The grade rule in words, for this eval's judgements. */
export function ruleWords(def: EvalDefinition): string {
  const checks = def.checks.length > 0;
  if (def.judge && checks) return `Any failed check makes the grade 0; otherwise the grade is the judge's ${def.judge.grade} score.`;
  if (def.judge) return `The grade is the judge's ${def.judge.grade} score.`;
  return 'The grade is 1 when every check passes and 0 when any fails, so its mean is the share that passed.';
}

/** Where passing starts, and how many grades a mean needs. */
export function thresholdWords(def: Pick<EvalDefinition, 'threshold' | 'readableN'>): string {
  return `Passing is ${def.threshold.toFixed(2)} or more; a mean needs ${def.readableN} grades to be read.`;
}

/**
 * The eval in plain words, as the card writes it: when it applies and what is
 * judged; the checks; the judge, what it reads and what it answers; the grade
 * rule; passing.
 */
export function evalSentences(def: EvalDefinition): string[] {
  const m = def.matcher;
  const out = [`When ${whenWords(m.when)}, ${windowWords(m.window, m.when)} is judged${m.once ? ', only the first time in a session' : ''}.`];
  if (def.checks.length > 0) out.push(`Checks: ${listWords(def.checks.map(checkWords))}.`);
  else out.push('No checks.');
  if (def.judge) {
    const others = def.judge.scores.filter((x) => x !== def.judge!.grade);
    out.push(`Judge: the “${def.judge.rubric}” rubric, reading ${contextWords(m.context)}, answering ${listWords(def.judge.scores.map((x) => `${/^[aeiou]/.test(x) ? 'an' : 'a'} ${x} score`))}${others.length > 0 ? ` (${listWords(others)} kept beside the grade as a measure)` : ''}.`);
  } else {
    out.push('No judge: checks only, so a grade costs nothing.');
  }
  out.push(`Grade: ${ruleWords(def).replace(/^./, (c) => c.toLowerCase())}`);
  out.push(thresholdWords(def));
  return out;
}

/** When a monitor's trigger grades a match. */
export function triggerWords(t: Trigger): string {
  switch (t.kind) {
    case 'on_match': return 'as soon as it matches';
    case 'after': return `${durationWords(t.ms)} after the match, or at close`;
    case 'quiet': return `once the session is quiet for ${durationWords(t.ms)}, or at close`;
    case 'at_close': return 'when the session closes';
  }
}

/** How many a monitor grades: `1 in 10, up to 50 an hour`; `every match, up to 60 an hour`. */
export function sampleWords(s: Monitor['sample']): string {
  const share = s.rate >= 1 ? 'every match' : `1 in ${Math.round(1 / s.rate)}`;
  return `${share}, up to ${s.ceilingPerHour} an hour`;
}

/** Which sessions a monitor watches: `sessions through latest labelled topic=refund-dispute`. */
export function filterWords(f: MonitorFilter): string {
  const parts = [f.ingresses.length === 0 ? 'every session' : `sessions through ${listWords(f.ingresses)}`];
  if (f.revisions && f.revisions.length > 0) parts.push(`on ${listWords(f.revisions)}`);
  if (f.partition) parts.push(`in partition ${f.partition}`);
  if (f.labels && f.labels.length > 0) parts.push(`labelled ${f.labels.map((l) => `${l.key}=${l.value}`).join(', ')}`);
  return parts.join(' ');
}

/** The policy as one sentence (the Monitors card): `grades a and b on sessions through latest, 1 in 10 up to 3 an hour, 24h after the match or at close`. */
export function policyWords(m: Pick<Monitor, 'evals' | 'filter' | 'sample' | 'trigger'>): string {
  return `grades ${listWords(m.evals)} on ${filterWords(m.filter)}, ${sampleWords(m.sample)}, ${triggerWords(m.trigger)}`;
}

/* A mean and its count, against an eval's line. */

/** pass: at or over the line; near: over it by under 0.05 (close to failing); fail: under it; unread: too few grades to read; none: no grade. */
export type CellTone = 'pass' | 'near' | 'fail' | 'unread' | 'none';

export const NEAR = 0.05;

export function cellTone(cell: MeanN | null, threshold: number, readableN: number): CellTone {
  if (!cell || cell.n === 0) return 'none';
  if (cell.n < readableN) return 'unread';
  if (cell.mean < threshold) return 'fail';
  return cell.mean < threshold + NEAR ? 'near' : 'pass';
}

/** A grade or a mean as the pages print it: two decimals (`0.83`), the scale's own. */
export const gradeText = (v: number) => v.toFixed(2);

/** A change of a mean in words: `up 0.02`, `down 0.05`, `level`. */
export function deltaWords(now: number, before: number): string {
  const d = Math.round((now - before) * 100) / 100;
  if (d === 0) return 'level';
  return `${d > 0 ? 'up' : 'down'} ${Math.abs(d).toFixed(2)}`;
}

/* The section's words, one line each (the card's "Words on these pages"). */

export const EXPLAIN = {
  eval: 'An eval is a question asked of a conversation: when this happens, was it good? It finds the moments, scores each one, and folds the scores into one grade.',
  grade: 'A grade is one eval’s score for one moment of one conversation, from 0 (bad) to 1 (good). Grades add up: a mean and a count, over any week or revision.',
  monitor: 'A monitor decides which live conversations get graded, how many of them, by which evals and when. It is what spends money on grading by itself, so it samples.',
  experiment: 'An experiment tries a change on past conversations before it goes live: replay them with the change and without, and let the evals say which is better.',
  benchmark: 'A benchmark is a fixed set of saved conversations every new revision is replayed against, so a drop shows up before customers see it.',
  probeShort: 'A probe is a quick what-if: replay one moment of one conversation with a change, in seconds, and see what the agent would have done.',
  matcher: 'The matcher says when the eval applies: the moment it looks for in a conversation, the part it judges (the window), and what the judge may read around it (the context).',
  check: 'A check is a plain yes-or-no test of what the agent did (a tool called with the right input, a reply that names an order). Checks are free.',
  judge: 'A judge is another agent that reads the conversation and scores it against a rubric. Each judgement is one model call, so it costs money.',
  measure: 'A measure is any other score the judge gives besides the grade (sentiment, say): kept and charted beside it, never deciding pass or fail.',
  threshold: 'The threshold is the line between passing and failing for this eval. A mean over too few grades is shown grey: two grades are not a trend.',
  sample: 'The sample is the share of matching conversations a monitor grades (1 in 10), and the ceiling the most it grades in an hour, which caps what it can spend.',
  clipped: 'Clipped means a match was picked for grading but the hourly ceiling was already reached, so it went ungraded. Busy hours are clipped first, which tilts the numbers.',
  due: 'Due means matched and waiting for the monitor’s trigger: a monitor that grades 24 hours later, or when the conversation goes quiet, holds the match until then.',
  trigger: 'The trigger says when a match is graded: at once, a while after, when the conversation goes quiet, or when it closes.',
  version: 'Every edit to an eval makes a new version, and every grade records the version that gave it, so a jump at a version change is the ruler moving, not the app.',
  liveRevision: 'A live revision is one an ingress serves right now: the configuration real customers are talking to.',
  candidate: 'A candidate is one change being tried: a few settings (a prompt, a model, a tool switched on) laid over the base revision. It is numbered (c1, c2) and never edited: a tweak is a new candidate, so every run still says exactly what it tried.',
  base: 'The base is the revision the experiment starts from, as customers get it today. Every candidate is compared against it, so it is the baseline: a delta is how much better or worse than the base.',
  case: 'A case is a saved moment of a real conversation: everything up to that point, and what happened next. Replaying it with a change shows what the agent would have done instead.',
  replay: 'A replay runs one case again, under one arm (the base or a candidate), from the saved point on; the evals then grade it exactly as they grade a live conversation.',
  run: 'A run replays every case under every arm it is given and grades each replay, so the arms can be compared case by case. It costs money: each replay is real model calls, and each judged grade one more.',
  confirmation: 'Confirmation cases are held back: never replayed while the candidates are being tweaked, so they cannot be tuned to. Confirm grades them once, at the end, as the honest test of the winner.',
  objective: 'The objective is how the experiment picks a winner: a weighted mean of its deciding evals, less a little for what each replay costs, so “better” is read against “dearer”.',
  gather: 'The gather is how the experiment finds its cases: an eval’s condition, with bounds (how far back, which revision, which ingress), run over past conversations. Re-running it finds new ones to keep or skip.',
  promote: 'Promote puts the winning candidate’s settings into the app’s draft. Nothing goes live until someone publishes the draft and points an ingress at the new revision.',
  benchmarkLong: 'A benchmark is a fixed set of saved conversations about one thing (order status, refunds), replayed on every new revision and folded into one score, so each revision can be compared with the ones before it.',
  score: 'A benchmark’s score is the mean of every grade its run gave, over every case and every eval that fired: one number per revision, from 0 (bad) to 1 (good).',
  bands: 'The bands are the benchmark’s own lines: at or over the good line is green, at or over the acceptable line yellow, under it red. Yellow can be the accepted state of a hard benchmark; a drop from one revision to the next is a regression.',
  probe: 'A probe is a quick what-if from one step of one conversation: replay it with one change and see what the agent does instead. Every eval that fires grades it, so the answer is a number, not only a transcript. Nothing is kept unless you keep it.',
  keep: 'Keep as case saves the probe’s moment into a benchmark or an experiment, so it is replayed again on later runs.',
  formalize: 'Formalize turns the probe into an experiment: its change becomes candidate c1 on the session’s revision, its moment the first case, and the evals that fired the ones that decide.',
  didNotFire: 'Didn’t fire means an eval matched the original conversation but not this replay: the change took the conversation somewhere the eval does not look, which is itself a finding.',
} as const;

/** A score's or a mean's band against a benchmark's two lines, in words. */
export const BAND_WORDS = { good: 'green, at or over the good line', acceptable: 'yellow, acceptable', below: 'red, under the acceptable line' } as const;

/** A delta in two decimals with its sign: `+0.07`, `−0.04`, `±0.00`. */
export function deltaText(d: number): string {
  const r = Math.round(d * 100) / 100;
  if (r === 0) return '±0.00';
  return `${r > 0 ? '+' : '−'}${Math.abs(r).toFixed(2)}`;
}

/** An overlay key's change in one line: `prompts.front.style: brief → two sentences at most`. */
export function changeWords(c: { key: string; from?: string; to: string }): string {
  return c.from !== undefined ? `${c.key}: ${c.from} → ${c.to}` : `${c.key}: set to ${c.to}`;
}

/** The gather's bounds as a phrase: `the last 14 days on r2 through latest and canary labelled topic=refund-dispute`. */
export function boundsWords(b: { days?: number; revisions?: string[]; ingresses?: string[]; labels?: { key: string; value: string }[] }): string {
  const parts = [b.days !== undefined ? `the last ${b.days} days` : 'any time'];
  if (b.revisions?.length) parts.push(`on ${listWords(b.revisions)}`);
  if (b.ingresses?.length) parts.push(`through ${listWords(b.ingresses)}`);
  if (b.labels?.length) parts.push(`labelled ${b.labels.map((l) => `${l.key}=${l.value}`).join(', ')}`);
  return parts.join(' ');
}

/** Each component's name, its page, and its explanation. */
export const COMPONENT: Record<QualityComponent, { word: string; plural: string; path: string; explain: string }> = {
  eval: { word: 'Eval', plural: 'Evals', path: 'evals', explain: EXPLAIN.eval },
  monitor: { word: 'Monitor', plural: 'Monitors', path: 'monitors', explain: EXPLAIN.monitor },
  experiment: { word: 'Experiment', plural: 'Experiments', path: 'experiments', explain: EXPLAIN.experiment },
  benchmark: { word: 'Benchmark', plural: 'Benchmarks', path: 'benchmarks', explain: EXPLAIN.benchmark },
  probe: { word: 'Probe', plural: 'Probes', path: 'probes', explain: EXPLAIN.probeShort },
};

/** The CLI's lines the pages show in place of a form (docs/2026-11-07-design-console-pages.md: composition is the CLI's), with the current values filled in. */
// Each line is the CLI's current spelling (cli/quality*.go; `arbor quality <noun> <verb> --help`):
// the record verbs are list, get, set, add and rm, a `set` from flags merges, and the
// experiment's acts are its own verbs (run, holdout, conclude, gather run, candidate drop|restore).
// The eval's threshold and readable count, and its judge's model, have no flag: the CLI
// writes the matcher, the checks and the judge (rubric, root, score) only.
export const recipes = {
  newEval: (app: string) => `arbor quality eval set <name> --app ${app} --matcher '{"when":{"tool_called":{"name":"<tool>"}}}' --check '{"slot":"recorded","call":"<tool>"}'`,
  setEval: (app: string, name: string, def: EvalDefinition) =>
    `arbor quality eval set ${name} --app ${app}${def.judge ? `${def.judge.agent.includes(':') ? '' : ` --judge ${def.judge.agent}`} --rubric ${shq(def.judge.rubric)} --score ${def.judge.grade}` : ''}`,
  newMonitor: (app: string) => `arbor quality monitor set <id> --app ${app} --ingress <ingress> --sample 0.1 --ceiling 10 --evals <eval> --trigger after:24h`,
  setMonitor: (app: string, m: Pick<Monitor, 'name' | 'sample' | 'trigger' | 'evals'>) =>
    `arbor quality monitor set ${m.name} --app ${app} --sample ${m.sample.rate} --ceiling ${m.sample.ceilingPerHour} --trigger ${triggerFlag(m.trigger)}${m.evals.length ? ` --evals ${m.evals.join(',')}` : ''}`,
  newExperiment: (app: string) => `arbor quality experiment add --app ${app} --question '<the question>' --base <n> --eval <eval>`,
  runExperiment: (app: string, id: string, arms: readonly string[], _evals: readonly string[]) =>
    // The run grades by the experiment's own deciding evals: the CLI has no flag to pick them per run.
    `arbor quality experiment run ${id} --app ${app}${arms.map((a) => ` --candidate ${a}`).join('')}`,
  confirm: (app: string, id: string) => `arbor quality experiment holdout ${id} --app ${app}`,
  promote: (app: string, id: string, c: string) => `arbor quality experiment conclude ${id} --promote ${c} --app ${app}`,
  abandon: (app: string, id: string) => `arbor quality experiment conclude ${id} --abandon --app ${app}`,
  newCandidate: (app: string, id: string) => `arbor quality experiment candidate add ${id} --app ${app} --set <key>=<value>`,
  dropCandidate: (app: string, id: string, c: string, restore: boolean) => `arbor quality experiment candidate ${restore ? 'restore' : 'drop'} ${id} ${c} --app ${app}`,
  gather: (app: string, id: string) => `arbor quality experiment gather run ${id} --app ${app}`,
  runBenchmark: (app: string, name: string, revisions: readonly string[]) => `arbor quality benchmark run ${name} ${revisions.join(' ')} --app ${app}`,
  newBenchmark: (app: string) => `arbor quality benchmark set <name> --app ${app} --note '<what it measures and why>' --good 0.85 --acceptable 0.70`,
  setBenchmark: (app: string, name: string, b: { good: number; acceptable: number }) => `arbor quality benchmark set ${name} --app ${app} --good ${b.good.toFixed(2)} --acceptable ${b.acceptable.toFixed(2)} --note '<what it measures and why>'`,
  probe: (app: string) => `arbor quality probe add --app ${app} --session <id> --at <position> --set <key>=<value>`,
  keepCase: (app: string, probe: string, owner?: { kind: 'experiment' | 'benchmark'; id: string }) =>
    `arbor quality probe keep ${probe} --app ${app} ${owner ? `--${owner.kind} ${owner.id}` : '--experiment <experiment>'}`,
  formalize: (app: string, probe: string) => `arbor quality probe formalize ${probe} --app ${app} --question '<the question>'`,
  gradeNow: (app: string, session: string, ev: string) => `arbor quality eval grade ${ev} --app ${app} --session ${session}`,
};

/** A shell word in single quotes (a quote inside closes, escapes and reopens). */
function shq(s: string): string {
  return `'${s.replace(/'/g, `'\\''`)}'`;
}

/** The trigger as `--trigger` spells it: on_match | after:<duration> | quiet:<duration> | at_close. */
function triggerFlag(t: Trigger): string {
  switch (t.kind) {
    case 'on_match': return 'on_match';
    case 'after': return `after:${durationWords(t.ms)}`;
    case 'quiet': return `quiet:${durationWords(t.ms)}`;
    case 'at_close': return 'at_close';
  }
}
