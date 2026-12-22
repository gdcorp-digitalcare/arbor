// The Quality pages' sentences, written from structure: the matcher's
// condition, window and context; the checks, the judge and the grade rule; a
// monitor's policy; a mean's tone against its eval's line.
import { describe, expect, it } from 'vitest';
import {
  cellTone, checkWords, deltaWords, durationWords, evalSentences, filterWords, listWords, matcherLine, policyWords, ruleWords, sampleWords, triggerWords, whenWords, windowWords,
} from '../words';
import { evalViewAt } from '../../../../data/mock/quality';
import type { EvalDefinition } from '../../../../data/qualityViews';

describe('the matcher in words', () => {
  it('each condition, and the compound with and and not', () => {
    expect(whenWords({ kind: 'actor_ran', actor: 'triage' })).toBe('triage runs');
    expect(whenWords({ kind: 'tool_called', tool: 'lookup_order' })).toBe('lookup_order is called');
    expect(whenWords({ kind: 'message_arrived', message: 'message', root: 'front' })).toBe('a message arrives at front');
    expect(whenWords({ kind: 'cap_fired', cap: 'app.budget' })).toBe('the app.budget cap fires');
    expect(whenWords({ kind: 'session_closed' })).toBe('the session closes');
    expect(whenWords({ kind: 'label_set', key: 'topic', value: 'refund-dispute' })).toBe('topic is set to refund-dispute');
    expect(whenWords({ kind: 'and', of: [{ kind: 'label_set', key: 'topic' }, { kind: 'not', of: { kind: 'tool_called', tool: 'issue_refund' } }] }))
      .toBe('topic is set and issue_refund is not called');
    expect(whenWords({ kind: 'or', of: [{ kind: 'actor_ran', actor: 'a' }, { kind: 'not', of: { kind: 'cap_fired', cap: 'x' } }] })).toBe('a runs or not (the x cap fires)');
  });

  it('the natural window is the condition\'s own slice; the others say how far', () => {
    expect(windowWords({ kind: 'natural' }, { kind: 'session_closed' })).toBe('the whole conversation');
    expect(windowWords({ kind: 'natural' }, { kind: 'tool_called', tool: 't' })).toBe('the call and the step that used its answer');
    expect(windowWords({ kind: 'steps', n: 4 }, { kind: 'session_closed' })).toBe('the next 4 steps');
  });

  it('the matcher on one line, as the eval\'s head says it', () => {
    expect(matcherLine(evalViewAt('triage-handoff').eval.definition))
      .toBe("when triage runs · window: its turn and its children's, until the parent's next step · context: everything before it");
    expect(matcherLine(evalViewAt('first-reply').eval.definition)).toMatch(/context: the last 3 turns before it · once a session$/);
  });
});

describe('the judgements and the rule in words', () => {
  it('the eval\'s paragraph: when, checks, the judge with its measures, the grade, passing', () => {
    expect(evalSentences(evalViewAt('resolution').eval.definition)).toEqual([
      'When the session closes, the whole conversation is judged, only the first time in a session.',
      "Checks: the state's resolved is true, or handed to a person.",
      'Judge: the “resolution” rubric, reading everything before it, answering an accomplished score and a sentiment score (sentiment kept beside the grade as a measure).',
      "Grade: any failed check makes the grade 0; otherwise the grade is the judge's accomplished score.",
      'Passing is 0.80 or more; a mean needs 10 grades to be read.',
    ]);
  });

  it('checks only: free, and the mean is the share that passed', () => {
    const def: EvalDefinition = evalViewAt('order-lookup').eval.definition;
    expect(ruleWords(def)).toMatch(/1 when every check passes/);
    expect(evalSentences(def)).toContain('No judge: checks only, so a grade costs nothing.');
    expect(checkWords({ kind: 'cost', underMicros: 20_000 })).toBe('the window costs under $0.0200');
  });
});

describe('a monitor\'s policy in words', () => {
  it('the parts and the sentence', () => {
    expect(durationWords(24 * 3_600_000)).toBe('24h');
    expect(durationWords(90 * 60_000)).toBe('90m');
    expect(durationWords(3 * 86_400_000)).toBe('3d');
    expect(triggerWords({ kind: 'quiet', ms: 2 * 3_600_000 })).toBe('once the session is quiet for 2h, or at close');
    expect(sampleWords({ rate: 0.1, ceilingPerHour: 50 })).toBe('1 in 10, up to 50 an hour');
    expect(sampleWords({ rate: 1, ceilingPerHour: 5 })).toBe('every match, up to 5 an hour');
    expect(filterWords({ ingresses: [] })).toBe('every session');
    expect(filterWords({ ingresses: ['web'], labels: [{ key: 'tier', value: 'enterprise' }] })).toBe('sessions through web labelled tier=enterprise');
    expect(policyWords({ evals: ['a', 'b'], filter: { ingresses: ['web'] }, sample: { rate: 0.1, ceilingPerHour: 50 }, trigger: { kind: 'after', ms: 86_400_000 } }))
      .toBe('grades a and b on sessions through web, 1 in 10, up to 50 an hour, 24h after the match, or at close');
    expect(listWords(['a', 'b', 'c'])).toBe('a, b and c');
  });
});

describe('a mean against its line', () => {
  it('pass, near, fail, unread, none; and a change in words', () => {
    expect(cellTone({ mean: 0.9, n: 20 }, 0.8, 10)).toBe('pass');
    expect(cellTone({ mean: 0.82, n: 20 }, 0.8, 10)).toBe('near');
    expect(cellTone({ mean: 0.7, n: 20 }, 0.8, 10)).toBe('fail');
    expect(cellTone({ mean: 0.1, n: 3 }, 0.8, 10)).toBe('unread');
    expect(cellTone(null, 0.8, 10)).toBe('none');
    expect(deltaWords(0.87, 0.85)).toBe('up 0.02');
    expect(deltaWords(0.8, 0.85)).toBe('down 0.05');
    expect(deltaWords(0.8, 0.8)).toBe('level');
  });
});
