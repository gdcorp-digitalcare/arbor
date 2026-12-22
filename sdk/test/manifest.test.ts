import { describe, expect, it } from 'vitest';

import { agent, bundle, extend, fromVar, prompt, wakePresets } from '../src/index';

describe('bundle manifest', () => {
  it('emits manifest v2: roots, the session declaration, agents, labels, vars, inputs; no audiences or grants', () => {
    const researcher = agent('researcher', { instructions: prompt('care/researcher'), defaults: { model: 'qwen3.8:27b' } });
    const front = agent('front', { instructions: fromVar('FRONT_PROMPT'), state: { turns: 0 } })
      .tools('dns.*', 'billing.lookup')
      .subagents(researcher)
      .labels({ sale_captured: { type: 'boolean', mutable: true } })
      .wake('chat');
    const observer = agent('observer', { instructions: prompt('care/observer') }).wiretap(front, { descendants: true, outbound: ['reply'] });
    const b = bundle({
      app: 'care',
      roots: [front, observer],
      session: { exposed: [{ root: front, events: { retract: false } }] },
      labels: { channel: { type: 'string', enum: ['web', 'sms'] } },
      vars: { FRONT_PROMPT: 'string' },
      inputs: { customer_id: 'string' },
    });

    const m = b.manifest();
    expect(Object.keys(m)).toEqual(['app', 'roots', 'session', 'agents', 'labels', 'vars', 'inputs']);
    expect(m).toEqual({
      app: 'care',
      roots: ['front', 'observer'],
      session: { exposed: [{ root: 'front', events: { retract: false } }] },
      agents: {
        front: {
          instructions: 'var:FRONT_PROMPT',
          initial_state: { turns: 0 },
          modules: {
            tools: { select: ['dns.*', 'billing.lookup'] },
            subagents: { templates: [{ template: 'researcher' }] },
            labels: { keys: { sale_captured: { type: 'boolean', mutable: true } } },
            wake: wakePresets.chat,
          },
        },
        observer: {
          instructions: 'prompt:care/observer',
          modules: { wiretap: { source: 'front', descendants: true, outbound: ['reply'] } },
        },
        researcher: {
          instructions: 'prompt:care/researcher',
          defaults: { model: 'qwen3.8:27b' },
          modules: {},
        },
      },
      labels: {
        channel: { type: 'string', enum: ['web', 'sms'] },
        sale_captured: { type: 'boolean', mutable: true },
      },
      vars: { FRONT_PROMPT: { type: 'string' } },
      inputs: { customer_id: { type: 'string' } },
    });
    expect(m).not.toHaveProperty('audiences');
    expect(m).not.toHaveProperty('grants');
    expect(m).not.toHaveProperty('params_schema');
  });

  it('emits model defaults with the wire (snake_case) keys', () => {
    const a = agent('a', {
      defaults: { model: 'qwen', api: 'chat', temperature: 0.3, topP: 0.9, maxTokens: 300, reasoning: 'none', options: { chat: { seed: 7 } } },
    });
    const b = agent('b', { defaults: { maxTokens: 200 } });
    const c = agent('c', { defaults: {} });
    const m = bundle({ app: 'x', roots: [a, b, c] , session: { exposed: [a, b, c] } }).manifest();
    expect(m.agents['a']?.defaults).toEqual({ model: 'qwen', api: 'chat', temperature: 0.3, top_p: 0.9, max_tokens: 300, reasoning: 'none', options: { chat: { seed: 7 } } });
    expect(Object.keys(m.agents['a']?.defaults ?? {})).toEqual(['model', 'api', 'temperature', 'top_p', 'max_tokens', 'reasoning', 'options']);
    expect(m.agents['b']?.defaults).toEqual({ max_tokens: 200 });
    expect(m.agents['b']?.defaults).not.toHaveProperty('maxTokens');
    expect(m.agents['c']).not.toHaveProperty('defaults');
  });

  it('discovers agents through subagents and wiretaps, once each', () => {
    const leaf = agent('leaf', { instructions: 'leaf' });
    const mid = agent('mid', { instructions: 'mid' }).subagents(leaf);
    const root = agent('root', { instructions: 'root' }).subagents(mid, { template: leaf, when: 'small jobs' });
    const watcher = agent('watcher').wiretap(leaf);
    const b = bundle({ app: 'x', roots: [root, watcher] , session: { exposed: [root, watcher] } });
    expect([...b.agents.keys()].sort()).toEqual(['leaf', 'mid', 'root', 'watcher']);
    expect(b.manifest().agents['root']?.modules['subagents']).toEqual({
      templates: [{ template: 'mid' }, { template: 'leaf', when: 'small jobs' }],
    });
  });

  it('stamps close_on_report on the template only when asked (model.md §7.3a)', () => {
    const leaf = agent('leaf', { instructions: 'leaf' });
    const root = agent('root', { instructions: 'root' }).subagents({ template: leaf, closeOnReport: true });
    const b = bundle({ app: 'x', roots: [root, leaf] , session: { exposed: [root, leaf] } });
    expect(b.manifest().agents['root']?.modules['subagents']).toEqual({
      templates: [{ template: 'leaf', close_on_report: true }],
    });

    const root2 = agent('root2', { instructions: 'root' }).subagents(leaf);
    const b2 = bundle({ app: 'x', roots: [root2, leaf] , session: { exposed: [root2, leaf] } });
    const templates = b2.manifest().agents['root2']?.modules['subagents'] as { templates: Array<Record<string, unknown>> };
    expect(templates.templates[0]).not.toHaveProperty('close_on_report');
  });

  it('rejects two different agents with one name', () => {
    const a1 = agent('a', { instructions: 'one' });
    const a2 = agent('a', { instructions: 'two' });
    expect(() => bundle({ app: 'x', roots: [a1, a2] , session: { exposed: [a1, a2] } })).toThrow(/two different agents are named "a"/);
    const boss = agent('boss').subagents(a2);
    expect(() => bundle({ app: 'x', roots: [a1, boss] , session: { exposed: [a1, boss] } })).toThrow(/two different agents are named "a"/);
  });

  it('refuses the retired gateways, entry, participants and partition, naming where each went', () => {
    const a = agent('a');
    expect(() => bundle({ app: 'x', roots: [a], entry: a } as never)).toThrow(/gateways are gone; say which roots the outside reaches with session: \{ exposed/);
    expect(() => bundle({ app: 'x', roots: [a], gateways: [{ name: 'web', actor: a, roles: ['user'] }] } as never)).toThrow(
      'bundle x: gateways are gone; say which roots the outside reaches with session: { exposed: [root, ...] }, and who may post to a root with its .participants([...])',
    );
    expect(() => bundle({ app: 'x', roots: [a], participants: { user: { max: 1, principal: true } } } as never)).toThrow(
      'bundle x: participants moved to session.roles (bundle({ session: { roles } }))',
    );
    expect(() => bundle({ app: 'x', roots: [a], inputs: { c: 'string' }, partition: 'c' } as never)).toThrow(
      'bundle x: partition moved to session.partition (bundle({ session: { partition: { by, mode, from } } }))',
    );
  });

  it('bundle({ session }): roles, the partition with its source, and the exposed roots with their signals', () => {
    const desk = agent('desk', { instructions: 'x' }).participants(['customer', 'employee']);
    const lobby = agent('lobby', { instructions: 'x' });
    const coach = agent('coach', { instructions: 'x' });
    const b = bundle({
      app: 'support',
      roots: [desk, lobby, coach],
      inputs: { account: 'string' },
      session: {
        roles: { customer: { max: 2, principal: true }, employee: { max: 3 } },
        partition: { by: 'account', mode: 'one', from: 'identity.subject' },
        exposed: [{ root: desk, events: { retract: true } }, lobby],
      },
    });
    expect(b.exposed).toEqual(['desk', 'lobby']);
    expect(b.manifest().session).toEqual({
      roles: { customer: { max: 2, principal: true, join: 'self' }, employee: { max: 3, join: 'self' } },
      partition: { by: 'account', mode: 'one', from: 'identity.subject' },
      exposed: [{ root: 'desk', events: { retract: true } }, { root: 'lobby' }],
    });
    expect(bundle({ app: 'support', roots: [desk], session: { exposed: ['desk'] } }).manifest().session).toEqual({ exposed: [{ root: 'desk' }] });
    const refused: [string, unknown][] = [
      ['session: unknown field "gateways"', { gateways: [] }],
      ['session.exposed is a list', { exposed: 'desk' }],
      ['session.exposed[0]: unknown field "actor"', { exposed: [{ root: desk, actor: desk }] }],
      ['session.exposed[0].events: unknown signal "typing"', { exposed: [{ root: desk, events: { typing: true } }] }],
      ['session.exposed[0].events.retract is true or false', { exposed: [{ root: desk, events: { retract: 'yes' } }] }],
      ['session: partition.from is input, identity.subject', { partition: { by: 'account', from: 'cookie' }, exposed: [desk] }],
      ['exactly one', { roles: { customer: { max: 1 } }, exposed: [desk] }],
    ];
    for (const [msg, session] of refused) {
      expect(() => bundle({ app: 'support', roots: [desk], inputs: { account: 'string' }, session: session as never }), msg).toThrow(msg);
    }
  });

  it('rejects an undeclared var and unknown string references', () => {
    const a = agent('a');
    expect(() => bundle({ app: 'x', roots: [agent('v', { instructions: fromVar('NOPE') })] , session: { exposed: [agent('v', { instructions: fromVar('NOPE') })] } })).toThrow(/reads var "NOPE"/);
    expect(() => bundle({ app: 'x', roots: [agent('w').wiretap('ghost')] , session: { exposed: [agent('w').wiretap('ghost')] } })).toThrow(/wiretaps "ghost"/);
    expect(() => bundle({ app: 'x', roots: [agent('s').subagents({ template: 'ghost' })] , session: { exposed: [agent('s').subagents({ template: 'ghost' })] } })).toThrow(/template "ghost"/);
    expect(() => bundle({ app: '', roots: [a] , session: { exposed: [a] } })).toThrow(/bundle app/);
    expect(() => bundle({ app: 'x', roots: [] , session: { exposed: [] } })).toThrow(/at least one root/);
  });

  it('context(): the context module lands in the manifest', () => {
    const a = agent('a', { instructions: 'x' }).context({ maxMemory: 20 });
    const m = a.modules.find((x) => x.name === 'context')!;
    expect(m.host).toBe('context');
    expect(m.config).toEqual({ max_memory: 20 });
    expect(agent('b').context().modules[0]!.config).toEqual({});
    expect(agent('b').context({ maintenance: 'small-model', compactAfter: 10, compaction: false }).modules[0]!.config).toEqual({
      maintenance: 'small-model',
      compact_after: 10,
      no_compaction: true,
    });
    expect(() => agent('c').context({ maxMemory: 0 })).toThrow(/positive integer/);
    expect(() => agent('c').context({ maintenance: '' })).toThrow(/model name/);
    expect(() => agent('d').context().context()).toThrow(/attached twice/);
  });

  it('context(): remember, inherit and maxFactChars are gone (memory is the app\'s memory module)', () => {
    // @ts-expect-error remember is not a context option: declare bundle({ uses: { memory } })
    expect(() => agent('a').context({ remember: true })).toThrow(/remember is gone; .*uses: \{ memory/);
    // @ts-expect-error inherit is not a context option
    expect(() => agent('a').context({ inherit: 'role' })).toThrow(/inherit is gone/);
    // @ts-expect-error maxFactChars is not a context option
    expect(() => agent('a').context({ maxFactChars: 200 })).toThrow(/maxFactChars is gone/);
  });

  it('context(): the context-strategy knobs land in the manifest as snake_case keys', () => {
    expect(
      agent('a').context({ strategy: 'care', maxInputTokens: 8000, foldTo: 0.5, childReportMaxChars: 2000 }).modules[0]!.config,
    ).toEqual({
      strategy: 'care',
      max_input_tokens: 8000,
      fold_to: 0.5,
      child_report_max_chars: 2000,
    });
    // childReportMaxChars may be negative (no cap); maxInputTokens may be 0 (item counts only)
    expect(agent('b').context({ maxInputTokens: 0, childReportMaxChars: -1 }).modules[0]!.config).toEqual({
      max_input_tokens: 0,
      child_report_max_chars: -1,
    });
    expect(() => agent('c').context({ strategy: '' })).toThrow(/non-empty name/);
    expect(() => agent('c').context({ maxInputTokens: -1 })).toThrow(/non-negative integer/);
    expect(() => agent('c').context({ maxInputTokens: 1.5 })).toThrow(/non-negative integer/);
    expect(() => agent('c').context({ foldTo: 0 })).toThrow(/\(0, 1\]/);
    expect(() => agent('c').context({ foldTo: 1.5 })).toThrow(/\(0, 1\]/);
    expect(() => agent('c').context({ childReportMaxChars: 1.5 })).toThrow(/must be an integer/);
  });

  it('uses.memory: declared notes, groups as names, scopes; defaults are left to the node', () => {
    const table = agent('table', { instructions: 'x' });
    const whisper = agent('whisper', { instructions: 'x' });
    const m = bundle({
      app: 'rpg', roots: [table, whisper], inputs: { campaign: 'string' }, session: { partition: 'campaign' },
      uses: {
        memory: {
          groups: { narrator: [table, 'whisper'] },
          notes: {
            world: { across: 'partition', description: 'where we are' },
            secrets: { across: 'partition', among: 'narrator' },
            tonight: { among: 'narrator' },
            mine: { among: 'actor' },
            scene: {},
            'v2.draft_x-Y:1': { across: 'app', among: 'definition' },
          },
          scopes: ['session/definition', 'app/all', 'app/all'],
        },
      },
    }).manifest();
    expect(m.session?.partition).toEqual({ by: 'campaign' });
    expect(m).not.toHaveProperty('groups');
    expect(m.uses).toEqual({
      memory: {
        groups: { narrator: ['table', 'whisper'] },
        notes: {
          world: { across: 'partition', description: 'where we are' },
          secrets: { across: 'partition', among: 'narrator' },
          tonight: { among: 'narrator' },
          mine: { among: 'actor' },
          scene: {},
          'v2.draft_x-Y:1': { across: 'app', among: 'definition' },
        },
        scopes: ['session/definition', 'app/all'],
      },
    });
    // working memory alone: {} (every agent gets remember, recall and forget)
    expect(bundle({ app: 'x', roots: [table], session: { exposed: [table] }, uses: { memory: {} } }).manifest().uses).toEqual({ memory: {} });
    // agents carry no notes module any more
    expect(m.agents['table']?.modules).toEqual({});
  });

  it('uses.memory: keys, cells, descriptions and scopes are checked at bundle() time', () => {
    const a = agent('a', { instructions: 'x' });
    const mem = (memory: unknown) => () => bundle({ app: 'x', roots: [a], session: { exposed: [a] }, uses: { memory: memory as never } });
    for (const key of ['a b', 'a/b', '', 'x'.repeat(129), 'tab\there']) {
      expect(mem({ notes: { [key]: {} } }), JSON.stringify(key)).toThrow(/is not a note key/);
    }
    expect(mem({ notes: { ['x'.repeat(128)]: {} } })).not.toThrow();
    expect(mem({ notes: { x: { across: 'galaxy' } } })).toThrow(/uses\.memory\.notes\.x: unknown across "galaxy"/);
    expect(mem({ notes: { x: { among: 'Narrator' } } })).toThrow(/uses\.memory\.notes\.x: unknown among "Narrator"/);
    expect(mem({ notes: { x: { across: 'partition', among: 'actor' } } })).toThrow(/among actor names agents of one session; it cannot cross a partition/);
    expect(mem({ notes: { x: { across: 'app', among: 'subtree' } } })).toThrow(/cannot cross a app/);
    expect(mem({ notes: { x: { across: 'app', among: 'definition' } } })).not.toThrow();
    expect(mem({ notes: { x: { scope: 'app' } } })).toThrow(/notes\.x: unknown field "scope"/);
    expect(mem({ notes: { x: 'app' } })).toThrow(/notes\.x is \{ across\?, among\?, description\? \}/);
    expect(mem({ notes: { x: { description: 'two\nlines' } } })).toThrow(/one line of at most 200/);
    expect(mem({ notes: { x: { description: 'd'.repeat(201) } } })).toThrow(/one line of at most 200/);
    expect(mem({ notes: { x: { description: 'd'.repeat(200) } } })).not.toThrow();
    expect(mem({ scopes: ['app'] })).toThrow(/scopes: "app" is not "<across>\/<among>"/);
    expect(mem({ scopes: ['app/actor'] })).toThrow(/scopes: "app\/actor": among actor .* cannot cross a app/);
    expect(mem({ scopes: ['session/narrator'] })).toThrow(/among group "narrator", which uses\.memory\.groups does not declare/);
    expect(mem({ scopes: 'app/all' })).toThrow(/scopes is a list/);
    expect(mem({ notez: {} })).toThrow(/unknown field "notez"/);
    expect(mem([])).toThrow(/uses\.memory is \{ groups\?, notes\?, scopes\? \}/);
  });

  it('uses.memory.groups: names are checked, members become names and must be in the bundle; a note among an undeclared group throws', () => {
    const a = agent('a', { instructions: 'x' });
    const mem = (memory: unknown) => () => bundle({ app: 'x', roots: [a], session: { exposed: [a] }, uses: { memory: memory as never } });
    expect(mem({ notes: { s: { among: 'narrator' } } })).toThrow(/notes\.s: among group "narrator", which uses\.memory\.groups does not declare/);
    for (const name of ['all', 'actor', 'definition', 'subtree', 'Narrator', '1x']) {
      expect(mem({ groups: { [name]: [a] } }), name).toThrow(/not a group name/);
    }
    expect(mem({ groups: { narrator: [] } })).toThrow(/at least one agent/);
    // (a contract change: an unknown member was the linter's groups/unknown-agent; the SDK knows the bundle's agents now)
    expect(mem({ groups: { narrator: ['a', 'ghost'] } })).toThrow(/groups\.narrator: "ghost" is not an agent of the bundle/);
    expect(mem({ groups: { narrator: [agent('a', { instructions: 'other' })] } })).toThrow(/the agent named "a" is not the one in the bundle/);
    expect(bundle({ app: 'x', roots: [a], session: { exposed: [a] }, uses: { memory: { groups: { narrator: [a] }, notes: { s: { among: 'narrator' } } } } }).manifest().uses).toEqual({
      memory: { groups: { narrator: ['a'] }, notes: { s: { among: 'narrator' } } },
    });
    // the top-level groups key is gone
    expect(() => bundle({ app: 'x', roots: [a], session: { exposed: [a] }, groups: { narrator: [a] } } as never)).toThrow(/groups moved under uses\.memory\.groups/);
  });

  it('notes(): is gone; memory is declared once, in uses.memory', () => {
    // @ts-expect-error .notes() no longer exists on an agent
    expect(agent('a').notes).toBeUndefined();
  });

  it('merges agent labels into the bundle schema and rejects conflicting specs', () => {
    const a = agent('a').labels({ tier: 'string' });
    const b = agent('b').labels({ tier: 'string' });
    expect(bundle({ app: 'x', roots: [a, b] , session: { exposed: [a, b] } }).manifest().labels).toEqual({ tier: { type: 'string' } });
    const c = agent('c').labels({ tier: { type: 'string', enum: ['gold'] } });
    expect(() => bundle({ app: 'x', roots: [a, c] , session: { exposed: [a, c] } })).toThrow(/label "tier" is declared twice/);
    expect(() => agent('d').labels({ n: { type: 'integer', enum: ['1'] } })).toThrow(/enum and pattern apply to string/);
    expect(() => agent('e').labels({ n: 'float' as 'string' })).toThrow(/unknown type "float"/);
  });
});

describe('agent definitions', () => {
  it('are frozen values; every method returns a new definition', () => {
    const base = agent('a', { instructions: 'x' });
    const withTools = base.tools('dns.*');
    const withHooks = withTools.hooks({ boot: () => {} });
    expect(withTools).not.toBe(base);
    expect(base.modules).toEqual([]);
    expect(withTools.modules.map((m) => m.name)).toEqual(['tools']);
    expect(withHooks.modules.map((m) => m.name)).toEqual(['tools']);
    expect(Object.keys(withHooks.hookSet)).toEqual(['boot']);
    expect(Object.isFrozen(base)).toBe(true);
    expect(Object.isFrozen(base.config)).toBe(true);
    expect(Object.isFrozen(withTools.modules)).toBe(true);
    expect(() => {
      (base as { name: string }).name = 'z';
    }).toThrow();
  });

  it('extend copies modules and hooks with config overrides', () => {
    const boot = () => {};
    const researcher = agent('researcher', { instructions: prompt('r'), defaults: { model: 'small' } }).tools('search.*').hooks({ boot });
    const deep = extend(researcher, { name: 'deep-researcher', defaults: { model: 'big' } });
    expect(deep.name).toBe('deep-researcher');
    expect(deep.config).toEqual({ instructions: { prompt: 'r' }, defaults: { model: 'big' } });
    expect(deep.modules).toEqual(researcher.modules);
    expect(deep.hookSet.boot).toBe(boot);
    expect(researcher.config.defaults).toEqual({ model: 'small' });
    expect(extend(researcher, {}).name).toBe('researcher');
  });

  it('validates names, instructions, modules, and wake arguments', () => {
    expect(() => agent('bad name')).toThrow(/whitespace/);
    expect(() => agent('a:b')).toThrow(/whitespace or ':'/);
    expect(() => agent('a', { instructions: { nope: 1 } as unknown as string })).toThrow(/instructions must be/);
    expect(() => prompt('')).toThrow(/id is required/);
    expect(() => fromVar('bad-name')).toThrow(/not a var name/);
    expect(() => agent('a').tools()).toThrow(/at least one selector/);
    expect(() => agent('a').tools({ loading: 'all' })).toThrow(/at least one selector/);
    expect(() => agent('a').wake('chat').wake('voice')).toThrow(/attached twice/);
    expect(() => agent('a').wake('slack' as 'chat')).toThrow(/unknown preset "slack"/);
    expect(agent('a').wake({ maxSteps: 3 }).modules[0]?.config).toEqual({ maxSteps: 3 });
    expect(agent('a').wake({ on: ['wiretap'], batch: { count: 10, within: '10s' } }).modules[0]?.config).toEqual({ on: ['wiretap'], batch: { count: 10, within: '10s' } });
    expect(() => agent('a').wake({ batch: {} as never })).toThrow(/batch needs/);
    expect(() => agent('a').wake({ batch: { count: 0 } as never })).toThrow(/batch needs/);
    expect(() => agent('a').wake({ batch: { count: 5 } as never })).toThrow(/needs a within/);
    expect(agent('a').wake({ batch: { within: '10s' } }).modules[0]?.config).toEqual({ batch: { within: '10s' } });
    expect(() => agent('a').wake({ on: [] })).toThrow(/at least one/);
    expect(agent('a').wake({ policy: 'join', options: { children: 'all' } }).modules[0]?.config).toEqual({ policy: 'join', children: 'all' });
    expect(agent('a').wake('voice').modules[0]?.config).toEqual(wakePresets.voice);
    expect(wakePresets.voice.onNewMessage).toBe('redirect');
    expect(wakePresets.chat.onNewMessage).toBeUndefined(); // steer, the runtime's default
    expect(agent('a').wake({ mergeMidTurn: true, onNewMessage: 'interrupt', maxRedirects: 2 }).modules[0]?.config).toEqual({
      mergeMidTurn: true,
      onNewMessage: 'interrupt',
      maxRedirects: 2,
    });
    expect(() => agent('a').wake({ onNewMessage: 'shout' as 'steer' })).toThrow(/onNewMessage must be one of steer, redirect, interrupt/);
    expect(() => agent('a').wake({ maxRedirects: 0 })).toThrow(/maxRedirects must be a positive integer/);
  });

  it('.tool() validates the definition and rejects a second tool of the same name', () => {
    const ok = { name: 'lookup', description: 'looks', params: { type: 'object' }, handler: () => null };
    expect(agent('a').tool(ok).modules.map((m) => m.name)).toEqual(['lookup']);
    expect(() => agent('a').tool(ok).tool(ok)).toThrow(/tool "lookup" is already defined on agent "a"/);
    expect(() => agent('a').tool(ok).tool({ ...ok, name: 'lookup' })).toThrow(/already defined/);
    expect(() => agent('a').use({ name: 'meter', tools: [ok] }).tool(ok)).toThrow(/tool "lookup" is already defined on agent "a"/);
    expect(() => agent('a').tool({ ...ok, name: 'has space' })).toThrow(/"has space" is not a tool name/);
    expect(() => agent('a').tool({ ...ok, name: '' })).toThrow(/not a tool name/);
    expect(() => agent('a').tool({ ...ok, name: 'a.b' })).toThrow(/not a tool name/);
    expect(() => agent('a').tool({ ...ok, name: 'x'.repeat(65) })).toThrow(/not a tool name/);
    expect(() => agent('a').tool({ ...ok, description: '' })).toThrow(/"lookup" needs a description/);
    expect(() => agent('a').tool({ ...ok, params: { type: 'string' } })).toThrow(/params must be an object schema/);
    expect(() => agent('a').tool({ ...ok, params: undefined as unknown as { type: 'object' } })).toThrow(/params must be an object schema/);
    expect(() => agent('a').tool({ ...ok, handler: undefined as unknown as () => null })).toThrow(/needs a handler function/);
  });

  it('hooks merge by name across calls', () => {
    const a = () => {};
    const b = () => {};
    const c = () => {};
    const def = agent('a').hooks({ boot: a, terminate: b }).hooks({ boot: c });
    expect(def.hookSet).toEqual({ boot: c, terminate: b });
  });
});

describe('tools() options', () => {
  it('emits the loading options into the manifest; selectors alone stay {select}', () => {
    expect(agent('a').tools('dns.*').modules[0]?.config).toEqual({ select: ['dns.*'] });
    const def = agent('a').tools('dns.*', 'billing.lookup', { loading: 'progressive', threshold: 10, core: ['dns.lookup', 'billing.*'], maxLoaded: 5 });
    expect(def.modules[0]?.config).toEqual({ select: ['dns.*', 'billing.lookup'], loading: 'progressive', threshold: 10, core: ['dns.lookup', 'billing.*'], max_loaded: 5 });
    expect(agent('a').tools('*', { loading: 'all' }).modules[0]?.config).toEqual({ select: ['*'], loading: 'all' });
  });

  it('validates the options and the selectors', () => {
    expect(() => agent('a').tools('dns.*', { loading: 'lazy' as 'all' })).toThrow(/loading must be/);
    expect(() => agent('a').tools('dns.*', { threshold: 0 })).toThrow(/threshold must be a positive integer/);
    expect(() => agent('a').tools('dns.*', { maxLoaded: 1.5 })).toThrow(/maxLoaded must be a positive integer/);
    expect(() => agent('a').tools('dns.*', { core: ['a b'] })).toThrow(/not a tool selector/);
    expect(() => agent('a').tools('dns.*', { nope: 1 } as unknown as { loading: 'all' })).toThrow(/unknown option "nope"/);
    expect(() => agent('a').tools('dns *')).toThrow(/not a tool selector/);
    expect(() => agent('a').tools('a*')).toThrow(/not a tool selector/);
  });
});

describe('declarations with defaults and model roles', () => {
  it('a var with a default is optional; the default is emitted as its wire string', () => {
    const a = agent('a', { instructions: fromVar('GREETING') });
    const m = bundle({
      app: 'demo',
      roots: [a],
      session: { exposed: [a] },
      vars: {
        GREETING: { type: 'string', default: 'Hello', description: 'the opening line' },
        API_BASE: 'string',
        LOUD: { type: 'boolean', default: true },
        TRIES: { type: 'integer', default: 3 },
      },
    }).manifest();
    expect(m.vars).toEqual({
      GREETING: { type: 'string', default: 'Hello', description: 'the opening line' },
      API_BASE: { type: 'string' },
      LOUD: { type: 'boolean', default: 'true' },
      TRIES: { type: 'integer', default: '3' },
    });
  });

  it('refuses a default of another type, a default with required, and a default outside vars', () => {
    const a = agent('a');
    expect(() => bundle({ app: 'demo', roots: [a], session: { exposed: [a] }, vars: { N: { type: 'integer', default: 'many' } } })).toThrow(/vars.N: default "many" is not a integer/);
    expect(() => bundle({ app: 'demo', roots: [a], session: { exposed: [a] }, vars: { B: { type: 'boolean', default: 'yes' } } })).toThrow(/is not a boolean/);
    expect(() => bundle({ app: 'demo', roots: [a], session: { exposed: [a] }, vars: { S: { type: 'string', default: 1 as unknown as string } } })).toThrow(/is not a string/);
    expect(() => bundle({ app: 'demo', roots: [a], session: { exposed: [a] }, vars: { S: { type: 'string', default: 'x', required: true } } })).toThrow(/drop required/);
    expect(() => bundle({ app: 'demo', roots: [a], session: { exposed: [a] }, inputs: { S: { type: 'string', default: 'x' } as never } })).toThrow(/a default applies to vars only/);
  });

  it('agents name model roles the bundle declares; roles fall back to roles', () => {
    const front = agent('front', { model: 'fast' });
    const deep = agent('deep', { model: 'smart', defaults: { temperature: 0.2 } });
    const m = bundle({
      app: 'demo',
      roots: [front, deep],
      session: { exposed: [front, deep] },
      models: { fast: { description: 'cheap, quick replies' }, smart: { description: 'careful reasoning', default: 'fast' } },
    }).manifest();
    expect(m.models).toEqual({ fast: { description: 'cheap, quick replies' }, smart: { description: 'careful reasoning', default: 'fast' } });
    expect(m.agents['front']).toEqual({ model: 'fast', modules: {} });
    expect(Object.keys(m.agents['deep'] ?? {})).toEqual(['model', 'defaults', 'modules']);
    expect(Object.keys(m)).toEqual(['app', 'roots', 'session', 'agents', 'models']);
  });

  it('refuses an undeclared role, a bad name, a dangling default and a cycle', () => {
    expect(() => agent('a', { model: 'Fast' })).toThrow(/not a model role name/);
    expect(() => bundle({ app: 'demo', roots: [agent('a', { model: 'fast' })] , session: { exposed: [agent('a', { model: 'fast' })] } })).toThrow(/agent a runs on model role "fast", which bundle.models does not declare/);
    expect(() => bundle({ app: 'demo', roots: [agent('a')], session: { exposed: [agent('a')] }, models: { fast: { default: 'nope' } } })).toThrow(/falls back to "nope", which is not another declared role/);
    expect(() => bundle({ app: 'demo', roots: [agent('a')], session: { exposed: [agent('a')] }, models: { a: { default: 'b' }, b: { default: 'a' } } })).toThrow(/cycle/);
  });

  it('declares the partition by its input, or with its mode and source: { by, mode, from }', () => {
    const table = agent('table', { instructions: 'x' });
    const part = (partition: unknown) => bundle({ app: 'rpg', roots: [table], inputs: { campaign: 'string' }, session: { partition: partition as never } }).manifest().session?.partition;
    expect(part('campaign')).toEqual({ by: 'campaign' });
    for (const mode of ['many', 'one', 'once'] as const) {
      expect(part({ by: 'campaign', mode })).toEqual({ by: 'campaign', mode });
    }
    expect(part({ by: 'campaign' })).toEqual({ by: 'campaign' });
    expect(part({ by: 'campaign', from: 'identity.attr:campaign' })).toEqual({ by: 'campaign', from: 'identity.attr:campaign' });
    const decl = (partition: unknown) => () => part(partition);
    expect(decl({ by: 'campaign', mode: 'singleton' })).toThrow(/partition.mode is one of many, one, once/);
    expect(decl({ mode: 'one' })).toThrow(/partition must name a declared input/);
    expect(decl({ by: 'campaign', key: 'x' })).toThrow(/partition: unknown field "key"/);
    expect(decl('')).toThrow(/partition must name a declared input/);
  });
});
