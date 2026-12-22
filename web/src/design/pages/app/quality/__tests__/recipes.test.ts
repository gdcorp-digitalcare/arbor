import { describe, expect, it } from 'vitest';
import { recipes } from '../words';
import type { EvalDefinition } from '../../../../data/qualityViews';

// Every line the quality pages give a person to copy, built from the recipes
// with sample values, checked against the CLI's tree (cli/quality*.go,
// `arbor quality <noun> <verb> --help`; docs/2026-11-10-proposal-cli-rename.md).

const def: EvalDefinition = {
  matcher: { when: { kind: 'tool_called', tool: 'lookup_order' }, window: { kind: 'natural' }, context: { kind: 'before' }, once: false },
  checks: [],
  judge: { agent: 'arbor-quality:grader', rubric: "the agent's tone", scores: ['tone'], grade: 'tone' },
  rule: { kind: 'checks_gate_judge_scores' },
  threshold: 0.8,
  readableN: 5,
} as EvalDefinition;

const lines: Record<keyof typeof recipes, string> = {
  newEval: recipes.newEval('support'),
  setEval: recipes.setEval('support', 'tone', def),
  newMonitor: recipes.newMonitor('support'),
  setMonitor: recipes.setMonitor('support', { name: 'live', sample: { rate: 0.1, ceilingPerHour: 3 }, trigger: { kind: 'on_match' }, evals: ['a', 'b'] }),
  newExperiment: recipes.newExperiment('support'),
  runExperiment: recipes.runExperiment('support', 'x-1', ['c1', 'c2'], ['a']),
  confirm: recipes.confirm('support', 'x-1'),
  promote: recipes.promote('support', 'x-1', 'c2'),
  abandon: recipes.abandon('support', 'x-1'),
  newCandidate: recipes.newCandidate('support', 'x-1'),
  dropCandidate: recipes.dropCandidate('support', 'x-1', 'c2', false),
  gather: recipes.gather('support', 'x-1'),
  runBenchmark: recipes.runBenchmark('support', 'handoff', ['r1', 'r2']),
  newBenchmark: recipes.newBenchmark('support'),
  setBenchmark: recipes.setBenchmark('support', 'handoff', { good: 0.85, acceptable: 0.7 }),
  probe: recipes.probe('support'),
  keepCase: recipes.keepCase('support', 'p_1', { kind: 'benchmark', id: 'handoff' }),
  formalize: recipes.formalize('support', 'p_1'),
  gradeNow: recipes.gradeNow('support', 's_1', 'tone'),
};

/** Each command the recipes may name, with the flags it takes (from its --help). */
const TREE: Record<string, string[]> = {
  'quality eval set': ['app', 'matcher', 'check', 'rubric', 'judge', 'score', 'note', 'json'],
  'quality eval grade': ['app', 'session', 'json'],
  'quality monitor set': ['app', 'evals', 'trigger', 'sample', 'ceiling', 'ingress', 'revision', 'partition', 'label', 'name', 'note', 'off', 'json'],
  'quality experiment add': ['app', 'question', 'base', 'label', 'eval', 'objective', 'case', 'holdout', 'seed', 'overlay', 'prompt', 'set', 'json'],
  'quality experiment run': ['app', 'candidate', 'parallel', 'repeat', 'keep', 'fail-fast', 'cell-timeout', 'label', 'space', 'poll', 'backstop', 'json'],
  'quality experiment holdout': ['app', 'candidate', 'parallel', 'repeat', 'keep', 'fail-fast', 'cell-timeout', 'label', 'poll', 'backstop', 'json'],
  'quality experiment conclude': ['app', 'promote', 'from', 'abandon', 'note', 'json'],
  'quality experiment candidate add': ['app', 'overlay', 'prompt', 'set', 'note', 'json'],
  'quality experiment candidate drop': ['app', 'json'],
  'quality experiment candidate restore': ['app', 'json'],
  'quality experiment gather run': ['app', 'json'],
  'quality benchmark run': ['app', 'parallel', 'repeat', 'keep', 'fail-fast', 'cell-timeout', 'label', 'space', 'poll', 'backstop', 'json'],
  'quality benchmark set': ['app', 'every-revision', 'note', 'good', 'acceptable', 'json'],
  'quality probe add': ['app', 'session', 'at', 'revision', 'base', 'overlay', 'prompt', 'set', 'intercept', 'until', 'seed', 'label', 'wait', 'json'],
  'quality probe keep': ['app', 'experiment', 'benchmark', 'name', 'json'],
  'quality probe formalize': ['app', 'question', 'eval', 'objective', 'holdout', 'seed', 'json'],
};

const FORBIDDEN_VERBS = ['show', 'put', 'new', 'create', 'delete', 'remove'];
const DESTRUCTIVE = ['rm', 'purge', 'erase', 'discard', 'terminate', 'revoke', 'kill', 'reset', 'reissue'];

/** The command path: the words after `arbor` that the tree knows, longest first. */
function pathOf(line: string): string | undefined {
  const words = line.replace(/^arbor /, '').split(' ');
  for (let n = Math.min(4, words.length); n > 0; n--) {
    const p = words.slice(0, n).join(' ');
    if (p in TREE) return p;
  }
  return undefined;
}

describe('the quality recipes follow the CLI', () => {
  it.each(Object.entries(lines))('%s names a command and flags the CLI has', (_, line) => {
    expect(line.startsWith('arbor quality ')).toBe(true);
    const path = pathOf(line);
    expect(path, line).toBeDefined();
    const verbs = path!.split(' ');
    for (const v of FORBIDDEN_VERBS) expect(verbs, line).not.toContain(v);
    const flags = Array.from(line.matchAll(/(?:^| )--([a-z][a-z-]*)/g), (m) => m[1]!);
    for (const f of flags) expect(TREE[path!], `${line}: --${f}`).toContain(f);
    if (verbs.some((v) => DESTRUCTIVE.includes(v))) expect(flags, line).toContain('yes');
  });

  it('spells the trigger as --trigger takes it, and the evals as one --evals', () => {
    expect(lines.setMonitor).toContain('--trigger on_match --evals a,b');
    expect(recipes.setMonitor('a', { name: 'm', sample: { rate: 1, ceilingPerHour: 0 }, trigger: { kind: 'at_close' }, evals: [] })).toMatch(/--trigger at_close$/);
  });

  it('quotes a rubric with a quote in it as one shell word', () => {
    expect(lines.setEval).toBe(`arbor quality eval set tone --app support --rubric 'the agent'\\''s tone' --score tone`);
  });
});
