// The mock source for an app's Revisions views: support on the local
// environment, at the session fixture's moment, matching the app mock
// (mock/app.ts): latest → r2 on release 0.1.0-dev.1, published 3 d ago by
// richard; r1 the first, 12 d ago; three releases, the newest in no revision
// yet; a draft of three staged changes (a prompt, a model key, a cap). Any app
// name answers, as the same app under that name.
//
// The configuration is flat keys on catalog.SettingsSchema's paths
// (catalog/settings_schema.go), invented for support: its roots front and
// archivist, its actors front, triage and archivist, its tools, its two
// endpoints, its schedule. r2's keys are the table; r1 and the draft are r2
// with their differences applied. Nothing here ticks: the times are relative
// to the fixture's clock.
import { SESSION } from '../../story/pages/session-fixture';
import { environment } from '../../story/shells/fixture';
import { ViewError } from '../errors';
import {
  REVISIONS_ROUTES,
  type CompareView, type ConfigKey, type FileChange, type KeyChange, type KeyValue, type PromptRef, type ReleaseRow, type ReleaseView,
  type ReleasesView, type RevisionRow, type RevisionView, type RevisionsView, type SettingsHome, type SettingsOrigin,
} from '../revisionsViews';

const MINUTE = 60_000;
const HOUR = 60 * MINUTE;
const DAY = 24 * HOUR;
const iso = (d: Date) => d.toISOString();
const ago = (ms: number) => iso(new Date(SESSION.now.getTime() - ms));

/** A key of the table: [key, type, home, origin, effective, default when another document sets it, description]. */
type Row = [string, string, SettingsHome, SettingsOrigin, KeyValue, KeyValue | undefined, string];

const ENV: SettingsHome = 'environment';
const ANY: SettingsHome = 'any';

/** r2's configuration, in the schema's order (app, role, model, actor, prompt, tool, var, schedule, capability, http). */
const R2: Row[] = [
  ['app.lifetime.idle', 'duration', ANY, 'default', '30m', undefined, 'terminate after this long without a turn; 0 = never'],
  ['app.lifetime.max', 'duration', ANY, 'default', '24h', undefined, "the agent's maximum lifetime"],
  ['app.budget.session_micros', 'int', ANY, 'override', 100_000, 50_000, 'the default pool, in micro-dollars; 0 = none'],
  ['app.budget.soft_pct', 'int', ANY, 'default', 80, undefined, 'conserve mode from here, as a percentage of the pool'],
  ['app.budget.wrap_pct', 'int', ANY, 'default', 95, undefined, 'wrap_up mode from here, as a percentage of the pool'],
  ['app.budget.on_exhausted', 'enum', ANY, 'default', 'finish', undefined, 'finish lets a turn already talking to a person end it; refuse turns new messages away'],
  ['app.caps', 'list', ANY, 'override', [
    { counter: 'cost_micros', scope: 'session', thresholds: [{ at: 80_000, action: 'notify' }, { at: 100_000, action: 'stop' }] },
    { counter: 'tokens_in', scope: 'subtree', thresholds: [{ at: 400_000, action: 'tell' }] },
  ], undefined, "caps on the meter's counters beyond the budget's: a session cap is pinned on each new session, an actor or subtree cap on each root"],
  ['app.steps.cap', 'int', ANY, 'default', 2000, undefined, 'committed steps across the session before its entry root is told; 0 = none'],
  ['app.steps.grace', 'int', ANY, 'default', 200, undefined, "further steps before the session's actors are held; 0 = a tenth of the cap, at least 10"],
  ['app.guardrails.rules', 'list', ANY, 'default', [
    { match: 'issue_refund', action: 'approve', to: { role: 'employee' }, reason: 'a refund changes an order' },
    { match: 'lookup_order', action: 'approve', to: { operators: true }, reason: 'reading an order is logged' },
    { match: 'transfer_to_human', action: 'allow' },
  ], undefined, 'judged in order; the first whose match selects the tool decides'],
  ['app.guardrails.max_repeat_calls', 'int', ANY, 'default', 3, undefined, 'how many identical calls (name and arguments) a turn may make; 0 = unbounded'],
  ['app.loop.interim_text', 'enum', ANY, 'default', 'reply', undefined, "what the loop does with a model's text beside its tool calls"],
  ['app.retention.archive_after', 'duration', ANY, 'default', '336h', undefined, 'how long after it closes a session is archived'],
  ['app.retention.purge_after', 'duration', ANY, 'override', '8760h', undefined, 'how long an archive is kept before it is purged; absent keeps it for good'],
  ['app.supervisor.mode', 'enum', ANY, 'default', 'observe', undefined, 'observe diagnoses and leaves notes; heal may also steer, terminate a parked agent, or answer for a parked root'],
  ['app.tools.mock', 'enum', ENV, 'environment', 'refuse', undefined, "how the environment treats the bundle's mock tools"],
  ['app.model.provider', 'string', ENV, 'environment', 'cf', undefined, "one of the environment's providers"],
  ['app.model.model', 'string', ENV, 'environment', 'qwen3-30b', undefined, 'the model name'],
  ['role.customer', 'list', ANY, 'default', ['customer', 'anonymous'], undefined, 'who takes the customer role'],
  ['role.employee', 'list', ANY, 'default', ['employee'], undefined, 'who takes the employee role'],
  ['role.escalate', 'list', ANY, 'override', [{ attrs: { tier: 'enterprise' } }], undefined, 'who takes the escalate role'],
  ['model.fast.provider', 'string', ENV, 'environment', 'cf', undefined, "one of the environment's providers"],
  ['model.fast.model', 'string', ENV, 'environment', 'qwen3-30b', undefined, 'the model name'],
  ['model.smart.provider', 'string', ENV, 'environment', 'cf', undefined, "one of the environment's providers"],
  ['model.smart.model', 'string', ENV, 'environment', 'claude-sonnet-5', undefined, 'the model name'],
  ['model.smart.reasoning', 'enum', ENV, 'environment', 'medium', undefined, "a provider maps a level its model lacks to the nearest"],
  ['actor.front.lifetime.idle', 'duration', ANY, 'override', '45m', '30m', 'terminate after this long without a turn; 0 = never'],
  ['actor.front.tools.transfer_to_human', 'bool', ANY, 'default', true, undefined, 'whether the agent may load the tool'],
  ['actor.triage.model.reasoning', 'enum', ENV, 'override', 'medium', undefined, "a provider maps a level its model lacks to the nearest"],
  ['actor.triage.model.max_tokens', 'int', ENV, 'override', 4096, undefined, '0 = provider default'],
  ['actor.triage.caps', 'list', ANY, 'default', [{ counter: 'steps', scope: 'actor', thresholds: [{ at: 400, action: 'notify' }] }], undefined, 'caps on every actor of this definition, after the app-wide ones'],
  ['actor.triage.tools.issue_refund', 'bool', ANY, 'default', true, undefined, 'whether the agent may load the tool'],
  ['actor.archivist.lifetime.max', 'duration', ANY, 'default', '1h', undefined, "the agent's maximum lifetime"],
  ['prompt.front', 'string', ANY, 'default', 'store:front@stable', undefined, 'a prompt the bundle declares, by its id: a pointer or the text inline'],
  ['prompt.triage', 'string', ANY, 'override', 'store:triage@v4', 'store:triage@v2', 'a prompt the bundle declares, by its id: a pointer or the text inline'],
  ['prompt.archivist', 'string', ANY, 'default', 'file:prompts/archivist.md', undefined, 'a prompt the bundle declares, by its id: a pointer or the text inline'],
  ['tool.lookup_order.description', 'string', ANY, 'override', "Find an order by its number (A-12345) or by the customer's email; answers its status, items and the carrier's tracking id.", undefined, 'the description the model is shown'],
  ['tool.issue_refund.params.amount.description', 'string', ANY, 'default', "the amount in the order's currency, at most the order's total", undefined, "the parameter's description the model is shown"],
  ['var.store_name', 'string', ANY, 'override', 'Northwind Outfitters', 'Acme', 'a value for the var the bundle declares'],
  ['var.refund_auto_limit', 'string', ANY, 'override', '25', '0', 'a value for the var the bundle declares'],
  ['schedule.nightly-digest.spec', 'string', ENV, 'environment', '0 6 * * *', undefined, 'when it fires, in UTC: a cron expression or "every <duration>"'],
  ['schedule.nightly-digest.overlap', 'enum', ENV, 'environment', 'skip', undefined, 'skip drops a firing while the partition has a running session'],
  ['schedule.nightly-digest.paused', 'bool', ENV, 'environment', false, undefined, 'computes the next run but fires nothing'],
  ['capability.arbor:http.hosts', 'list', ENV, 'environment', ['orders.example', 'track.example'], undefined, 'the hosts arbor:http may reach'],
  ['capability.arbor:node.scopes', 'list', ENV, 'environment', ['sessions:read'], undefined, 'what arbor:node may do'],
  ['http.orders.url', 'string', ENV, 'environment', 'https://orders.example/api/v2', undefined, "the endpoint's base URL"],
  ['http.orders.credential', 'secret', ENV, 'environment', 'secret:orders-token', undefined, "what the endpoint's auth carries"],
  ['http.orders.timeout', 'duration', ANY, 'default', '15s', undefined, "the endpoint's default timeout"],
  ['http.carrier.url', 'string', ENV, 'environment', 'https://track.example/v1', undefined, "the endpoint's base URL"],
  ['http.carrier.credential', 'secret', ENV, 'environment', '${CARRIER_TOKEN}', undefined, "what the endpoint's auth carries"],
];

/** r1 against r2: the value r1 had (undefined: r1 did not have the key). */
const R1_BEFORE: Record<string, KeyValue | undefined> = {
  'app.budget.session_micros': 80_000,
  'prompt.triage': 'store:triage@v3',
  'role.escalate': undefined,
};

/** The draft against r2: what each staged change sets, who staged it, when, through what. */
const DRAFT = [
  { key: 'prompt.triage', after: 'store:triage@v5', by: 'richard', at: ago(2 * HOUR + 10 * MINUTE), via: 'promote' as const, promote: { experiment: 'faster transfers', candidate: 'c3' } },
  { key: 'actor.triage.model.reasoning', after: 'high', by: 'richard', at: ago(2 * HOUR + 40 * MINUTE), via: 'settings set' as const },
  {
    key: 'app.caps', by: 'local', at: ago(5 * HOUR), via: 'settings set' as const,
    after: [
      { counter: 'cost_micros', scope: 'session', thresholds: [{ at: 80_000, action: 'notify' }, { at: 120_000, action: 'stop' }] },
      { counter: 'tokens_in', scope: 'subtree', thresholds: [{ at: 400_000, action: 'tell' }] },
    ] as KeyValue,
  },
];

const RELEASES: ReleaseRow[] = [
  {
    version: '0.1.0-dev.2', at: ago(40 * MINUTE), by: 'local', build: 'sha256:5e0c1a7f93b2d64e8a1f0c3b7d92e4a6f18b5c0d', sdk: '0.9.4', bytes: 48_210,
    revisions: [], change: { files: 2, line: '2 files · a new tool (check_warranty)' },
    declares: { roots: ['front', 'archivist'], schedules: ['nightly-digest'], uses: ['memory', 'artifacts', 'schedules'] },
    contractChanged: true,
  },
  {
    version: SESSION.code, at: ago(3 * DAY + 3 * HOUR), by: 'richard', build: 'sha256:a41f7c2e09d8b35f6e2a1c4b8d07f9e3a26c5b1d', sdk: '0.9.4', bytes: 46_880,
    revisions: ['r2'], change: { files: 3, line: '3 files · the triage prompt file, a new role (escalate)' },
    declares: { roots: ['front', 'archivist'], schedules: ['nightly-digest'], uses: ['memory', 'artifacts', 'schedules'] },
  },
  {
    version: '0.1.0-dev.0', at: ago(12 * DAY + 6 * HOUR), by: 'local', build: 'sha256:0c93e5b1d7a24f8e6c0b3a9d5f17e2c4b8a06d3f', sdk: '0.9.3', bytes: 45_120,
    revisions: ['r1'],
    declares: { roots: ['front', 'archivist'], schedules: ['nightly-digest'], uses: ['memory', 'artifacts', 'schedules'] },
  },
];

/** The sources of each release: [path, bytes, source]; the newer ones as differences. */
const SOURCES: Record<string, { path: string; source: string }[]> = {
  '0.1.0-dev.0': [
    { path: 'app.ts', source: "import { bundle } from '@arbor/sdk';\nimport { front } from './actors/front';\nimport { triage } from './actors/triage';\nimport { archivist } from './actors/archivist';\n\nexport default bundle({\n  app: 'support',\n  roots: ['front', 'archivist'],\n  agents: { front, triage, archivist },\n  session: { roles: { customer: { seat: 'front' }, employee: { seat: 'triage' } } },\n  uses: { memory: {}, artifacts: { kinds: ['reply-draft'] }, schedules: {} },\n  schedules: { 'nightly-digest': { gateway: 'archivist', posts: 'digest' } },\n  http: { orders: {}, carrier: {} },\n});\n" },
    { path: 'actors/front.ts', source: "import { agent } from '@arbor/sdk';\n\nexport const front = agent({\n  model: 'fast',\n  instructions: { prompt: 'front' },\n  tools: ['transfer_to_human'],\n  peers: ['@root:triage'],\n});\n" },
    { path: 'actors/triage.ts', source: "import { agent } from '@arbor/sdk';\nimport { lookupOrder, issueRefund } from '../tools/orders';\n\nexport const triage = agent({\n  model: 'smart',\n  instructions: { prompt: 'triage' },\n  tools: [lookupOrder, issueRefund],\n});\n" },
    { path: 'actors/archivist.ts', source: "import { relay } from '@arbor/sdk';\n\nexport const archivist = relay({ endsSession: false, files: 'reply-draft' });\n" },
    { path: 'tools/orders.ts', source: "import { tool } from '@arbor/sdk';\nimport { http } from 'arbor:http';\n\nexport const lookupOrder = tool('lookup_order', async ({ order }) => http('orders').get(`/orders/${order}`));\nexport const issueRefund = tool('issue_refund', async ({ order, amount }) => http('orders').post(`/orders/${order}/refunds`, { amount }));\n" },
    { path: 'prompts/archivist.md', source: 'File every closed conversation with its outcome and the order it was about.\n' },
    { path: 'sheet.md', source: 'Support answers a store\'s customers about their orders.\n' },
  ],
};
SOURCES[SESSION.code] = SOURCES['0.1.0-dev.0']!.map((f) => (
  f.path === 'app.ts' ? { ...f, source: f.source.replace("employee: { seat: 'triage' } }", "employee: { seat: 'triage' }, escalate: { seat: 'triage' } }") }
    : f.path === 'actors/triage.ts' ? { ...f, source: f.source.replace("tools: [lookupOrder, issueRefund],", "tools: [lookupOrder, issueRefund],\n  defaults: { max_tokens: 4096 },") }
      : f.path === 'sheet.md' ? { ...f, source: `${f.source}\nA person approves anything that changes an order.\n` } : f
));
SOURCES['0.1.0-dev.2'] = [
  ...SOURCES[SESSION.code]!.map((f) => (
    f.path === 'actors/triage.ts' ? { ...f, source: f.source.replace('tools: [lookupOrder, issueRefund],', "tools: [lookupOrder, issueRefund, checkWarranty],").replace("import { lookupOrder, issueRefund } from '../tools/orders';", "import { lookupOrder, issueRefund } from '../tools/orders';\nimport { checkWarranty } from '../tools/warranty';") } : f
  )),
  { path: 'tools/warranty.ts', source: "import { tool } from '@arbor/sdk';\nimport { http } from 'arbor:http';\n\nexport const checkWarranty = tool('check_warranty', async ({ order }) => http('orders').get(`/orders/${order}/warranty`));\n" },
];

/** The prompts' texts at their versions. */
const PROMPTS: Record<string, PromptRef> = {
  front: { id: 'front', pointer: 'store:front@stable', version: 'v6', tag: { tag: 'stable', now: 'v6' }, by: 'richard', at: ago(9 * DAY), text: 'You are the front desk of {{store_name}}. Greet the customer, find out which order they mean, and hand the work to triage. Never promise a refund yourself.' },
  'triage@v3': { id: 'triage', pointer: 'store:triage@v3', version: 'v3', by: 'local', at: ago(13 * DAY), text: 'Look the order up. Draft the reply for front. Ask a person before anything that changes an order.' },
  'triage@v4': { id: 'triage', pointer: 'store:triage@v4', version: 'v4', by: 'richard', at: ago(4 * DAY), text: 'Look the order up with lookup_order before you answer. Draft the reply for front in two sentences or fewer. Refunds up to {{refund_auto_limit}} need no approval; ask a person before anything else that changes an order.' },
  'triage@v5': { id: 'triage', pointer: 'store:triage@v5', version: 'v5', by: 'promote', at: ago(2 * HOUR + 10 * MINUTE), text: 'Look the order up with lookup_order before you answer. When the customer asks for a person, transfer at once instead of drafting a reply. Draft the reply for front in two sentences or fewer. Refunds up to {{refund_auto_limit}} need no approval; ask a person before anything else that changes an order.' },
  archivist: { id: 'archivist', pointer: 'file:prompts/archivist.md', text: SOURCES['0.1.0-dev.0']!.find((f) => f.path === 'prompts/archivist.md')!.source },
};

const appOf = (name: string) => ({ name, environment: environment.name });

/** A configuration as a map, in the table's order. */
type Config = Map<string, Row>;

const r2Config = (): Config => new Map(R2.map((r) => [r[0], r]));

function r1Config(): Config {
  const c = r2Config();
  for (const [k, v] of Object.entries(R1_BEFORE)) {
    if (v === undefined) c.delete(k);
    else c.set(k, [...c.get(k)!.slice(0, 4), v, c.get(k)![5], c.get(k)![6]] as Row);
  }
  return c;
}

function draftConfig(): Config {
  const c = r2Config();
  for (const d of DRAFT) {
    const r = c.get(d.key)!;
    c.set(d.key, [r[0], r[1], r[2], 'override', d.after, r[3] === 'default' ? r[4] : r[5], r[6]]);
  }
  return c;
}

const same = (a: KeyValue | undefined, b: KeyValue | undefined) => JSON.stringify(a) === JSON.stringify(b);

/** Key by key, b against a, in b's order with a's removed keys after. */
function diff(a: Config, b: Config): KeyChange[] {
  const out: KeyChange[] = [];
  for (const [k, r] of b) {
    const was = a.get(k);
    if (!was) out.push({ key: k, kind: 'added', after: r[4] });
    else if (!same(was[4], r[4])) out.push({ key: k, kind: 'changed', before: was[4], after: r[4] });
  }
  for (const [k, r] of a) if (!b.has(k)) out.push({ key: k, kind: 'removed', before: r[4] });
  return out;
}

function counts(changes: KeyChange[]) {
  return {
    added: changes.filter((c) => c.kind === 'added').length,
    changed: changes.filter((c) => c.kind === 'changed').length,
    removed: changes.filter((c) => c.kind === 'removed').length,
  };
}

/** The file diff between two releases. */
function fileDiff(from: string, to: string): FileChange[] {
  const a = new Map((SOURCES[from] ?? []).map((f) => [f.path, f.source]));
  const b = new Map((SOURCES[to] ?? []).map((f) => [f.path, f.source]));
  const lines = (s: string) => s.split('\n');
  const out: FileChange[] = [];
  for (const [p, src] of b) {
    const was = a.get(p);
    if (was === undefined) out.push({ path: p, kind: 'added', plus: lines(src).length, minus: 0 });
    else if (was !== src) {
      const before = new Set(lines(was));
      const after = new Set(lines(src));
      out.push({ path: p, kind: 'changed', plus: lines(src).filter((l) => !before.has(l)).length, minus: lines(was).filter((l) => !after.has(l)).length });
    }
  }
  for (const [p, src] of a) if (!b.has(p)) out.push({ path: p, kind: 'removed', plus: 0, minus: lines(src).length });
  return out;
}

/** The revisions as the mock has them: number, release, its configuration, published when and by whom, labels, ingresses, sessions, benchmarks, warnings. */
function revisions() {
  return [
    {
      number: 'r2', release: SESSION.code, config: r2Config(), at: ago(3 * DAY + 2 * HOUR), by: 'richard', note: 'escalate role; triage prompt v4; a bigger pool',
      labels: ['latest'], ingresses: ['latest', 'canary', 'partners'], sessions: { pinned: 41, running: 11 },
      benchmarks: { green: 3, yellow: 1, red: 0, notRun: 1 }, warnings: [] as string[], parent: 'r1',
    },
    {
      number: 'r1', release: '0.1.0-dev.0', config: r1Config(), at: ago(12 * DAY + 5 * HOUR), by: 'local', note: 'first publish',
      labels: ['stable'], ingresses: [] as string[], sessions: { pinned: 63, running: 1 },
      benchmarks: { green: 2, yellow: 2, red: 0, notRun: 1 }, warnings: ['var.refund_auto_limit is unset: refunds of any amount ask for approval'], parent: undefined,
    },
  ];
}

const draftChanges = () => {
  const changes = diff(r2Config(), draftConfig());
  return DRAFT.map((d) => ({ ...changes.find((c) => c.key === d.key)!, by: d.by, at: d.at, via: d.via, ...(d.promote ? { promote: d.promote } : {}) }));
};

const DRAFT_WARNINGS = ["app.caps: the session's stop line at $0.1200 is above app.budget.session_micros ($0.1000), so the budget stops a session first"];

/** view/revisions for support (under the name asked for). */
export function revisionsView(name: string = 'support'): RevisionsView {
  const revs = revisions();
  const rows: RevisionRow[] = revs.map((r, i) => {
    const parent = revs[i + 1];
    const changes = diff(parent?.config ?? new Map(), r.config);
    const release = parent && parent.release !== r.release ? { from: parent.release, to: r.release, files: fileDiff(parent.release, r.release).length } : undefined;
    return {
      number: r.number, release: r.release, publishedAt: r.at, publishedBy: r.by, note: r.note, labels: r.labels, ingresses: r.ingresses,
      sessions: r.sessions, changes: { ...counts(changes), ...(release ? { release } : {}), ...(parent ? {} : { first: true }) }, benchmarks: r.benchmarks, warnings: r.warnings.length,
    };
  });
  const changes = draftChanges();
  const latest = changes.reduce((a, c) => (c.at > a.at ? c : a), changes[0]!);
  return {
    asOf: iso(SESSION.now),
    app: appOf(name),
    draft: {
      base: 'r2', baseMoved: false, release: SESSION.code, next: 'r3', stagedBy: latest.by, stagedAt: latest.at,
      changes, warnings: [...DRAFT_WARNINGS], blocks: [], ingressMoves: [{ ingress: 'canary', from: 'r2', to: 'r3' }],
    },
    unpublished: RELEASES.filter((r) => r.revisions!.length === 0).map((r) => ({ version: r.version, at: r.at!, by: r.by! })),
    revisions: rows,
    keys: { in: 'draft', keys: [...draftConfig().keys()] },
    routes: { publish: REVISIONS_ROUTES.publish, discard: REVISIONS_ROUTES.discard },
  };
}

const ROLES_DECLARED: Record<string, string[]> = {
  '0.1.0-dev.0': ['customer', 'employee'],
  [SESSION.code]: ['customer', 'employee', 'escalate'],
  '0.1.0-dev.2': ['customer', 'employee', 'escalate'],
};

function configKeys(config: Config, parent: Config | undefined): ConfigKey[] {
  const changes = parent ? new Map(diff(parent, config).map((c) => [c.key, c])) : new Map<string, KeyChange>();
  const keys: ConfigKey[] = [...config.values()].map(([key, type, home, origin, effective, def, description]) => {
    const c = changes.get(key);
    return {
      key, type, home, origin, effective, description,
      ...(def !== undefined ? { default: def } : {}),
      ...(c ? { change: c.kind, ...(c.kind === 'changed' ? { before: c.before } : {}) } : {}),
    };
  });
  for (const c of changes.values()) {
    if (c.kind !== 'removed') continue;
    const r = parent!.get(c.key)!;
    keys.push({ key: c.key, type: r[1], home: r[2], change: 'removed', before: c.before, description: r[6] });
  }
  return keys;
}

function promptsOf(config: Config): Record<string, PromptRef> {
  const out: Record<string, PromptRef> = {};
  for (const [key, , , , value] of config.values()) {
    if (!key.startsWith('prompt.')) continue;
    const id = key.slice('prompt.'.length);
    const pointer = String(value);
    const at = /@(v\d+)$/.exec(pointer)?.[1];
    out[id] = PROMPTS[at ? `${id}@${at}` : id] ?? { id, pointer, text: '' };
  }
  return out;
}

/** view/revisions/{rN} (and /draft); undefined for a revision the app does not have. */
export function revisionView(name: string, number: string): RevisionView | undefined {
  const revs = revisions();
  const routes = { publish: REVISIONS_ROUTES.publish, discard: REVISIONS_ROUTES.discard };
  if (number === 'draft') {
    const config = draftConfig();
    const changes = draftChanges();
    const latest = changes.reduce((a, c) => (c.at > a.at ? c : a), changes[0]!);
    const base = revs[0]!;
    return {
      asOf: iso(SESSION.now), app: appOf(name),
      head: {
        number: 'draft', state: 'draft', release: SESSION.code, build: RELEASES[1]!.build, at: latest.at, by: latest.by,
        parent: base.number, labels: [], ingresses: [], sessions: { pinned: 0, running: 0 },
        warnings: [...DRAFT_WARNINGS], blocks: [], next: 'r3', releases: RELEASES.length,
      },
      keys: configKeys(config, base.config),
      roles: rolesOf(config, SESSION.code),
      prompts: promptsOf(config),
      routes,
    };
  }
  const i = revs.findIndex((r) => r.number === number);
  if (i < 0) return undefined;
  const r = revs[i]!;
  const parent = revs[i + 1];
  return {
    asOf: iso(SESSION.now), app: appOf(name),
    head: {
      number: r.number, state: 'published', release: r.release, build: RELEASES.find((x) => x.version === r.release)!.build, at: r.at, by: r.by, note: r.note,
      ...(parent ? { parent: parent.number } : {}), labels: r.labels, ingresses: r.ingresses, sessions: r.sessions, warnings: r.warnings, releases: RELEASES.length,
    },
    keys: configKeys(r.config, parent?.config),
    roles: rolesOf(r.config, r.release),
    prompts: promptsOf(r.config),
    routes,
  };
}

function rolesOf(config: Config, release: string) {
  const declared = new Set(ROLES_DECLARED[release] ?? []);
  const mapped = [...config.keys()].filter((k) => k.startsWith('role.')).map((k) => k.slice('role.'.length));
  const names = [...new Set([...declared, ...mapped])];
  return names.map((n) => ({
    name: n, declared: declared.has(n),
    ...(n === 'customer' ? { note: 'seated at front' } : n === 'employee' || n === 'escalate' ? { note: 'seated at triage' } : {}),
  }));
}

/** view/revisions/compare?a=&b=: b against a; undefined when either is unknown. */
export function compareView(name: string, a: string, b: string): CompareView | undefined {
  void name;
  const revs = revisions();
  const config = (n: string) => (n === 'draft' ? draftConfig() : revs.find((r) => r.number === n)?.config);
  const release = (n: string) => (n === 'draft' ? SESSION.code : revs.find((r) => r.number === n)?.release);
  const ca = config(a);
  const cb = config(b);
  const ra = release(a);
  const rb = release(b);
  if (!ca || !cb || !ra || !rb) return undefined;
  return {
    a: { number: a, release: ra }, b: { number: b, release: rb },
    keys: diff(ca, cb),
    ...(ra !== rb ? { files: fileDiff(ra, rb) } : {}),
  };
}

/** view/revisions/releases. */
export function releasesView(name: string = 'support'): ReleasesView {
  return { asOf: iso(SESSION.now), app: appOf(name), releases: RELEASES.map((r) => ({ ...r })) };
}

const MANIFEST_ACTORS: Record<string, NonNullable<ReleaseView['manifest']>['actors']> = {
  base: [
    { name: 'front', kind: 'agent', model: 'fast', tools: ['transfer_to_human'] },
    { name: 'triage', kind: 'agent', model: 'smart', tools: ['lookup_order', 'issue_refund'] },
    { name: 'archivist', kind: 'relay', tools: [] },
  ],
};

/** view/revisions/releases/{v}; undefined for a version the app does not have. */
export function releaseView(name: string, version: string): ReleaseView | undefined {
  const i = RELEASES.findIndex((r) => r.version === version);
  if (i < 0) return undefined;
  const release = RELEASES[i]!;
  const previous = RELEASES[i + 1]?.version;
  const changes = previous ? new Map(fileDiff(previous, version).map((f) => [f.path, f])) : new Map<string, FileChange>();
  const actors = MANIFEST_ACTORS.base!.map((a) => (a.name === 'triage' && version === '0.1.0-dev.2' ? { ...a, tools: [...a.tools, 'check_warranty'] } : { ...a, tools: [...a.tools] }));
  return {
    asOf: iso(SESSION.now), app: appOf(name), release: { ...release },
    ...(previous ? { previous } : {}),
    manifest: {
      roots: [...release.declares!.roots],
      actors,
      roles: [...(ROLES_DECLARED[version] ?? [])],
      uses: [...release.declares!.uses],
      schedules: [{ name: 'nightly-digest', posts: 'digest to archivist' }],
      labels: [{ name: 'order', type: 'string' }, { name: 'channel', type: 'enum', required: true }],
      exposed: ['front'],
      http: ['orders', 'carrier'],
      imports: ['arbor:http'],
    },
    files: (SOURCES[version] ?? []).map((f) => {
      const c = changes.get(f.path);
      return { path: f.path, bytes: new TextEncoder().encode(f.source).length, source: f.source, ...(c ? { change: c.kind, plus: c.plus, minus: c.minus } : {}) };
    }),
  };
}

/* The loaders: the views as the API source would answer them (a promise). An unknown revision or release answers not_found. */

const notFound = (what: string, id: string) => new ViewError({ code: `not_found.${what}`, reason: `no ${what} ${id}`, retryable: false });

export async function revisionsList(name: string): Promise<RevisionsView> {
  return revisionsView(name);
}
export async function revision(name: string, number: string): Promise<RevisionView> {
  const v = revisionView(name, number);
  if (!v) throw notFound('revision', number);
  return v;
}
export async function compare(name: string, a: string, b: string): Promise<CompareView> {
  const v = compareView(name, a, b);
  if (!v) throw notFound('revision', `${a} or ${b}`);
  return v;
}
export async function releases(name: string): Promise<ReleasesView> {
  return releasesView(name);
}
export async function release(name: string, version: string): Promise<ReleaseView> {
  const v = releaseView(name, version);
  if (!v) throw notFound('release', version);
  return v;
}
