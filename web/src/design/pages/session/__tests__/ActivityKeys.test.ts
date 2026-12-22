// How an act is named in a URL (ActivityKeys.ts): an activity's id holds `:`, a key may hold `.` and `:`,
// and the separators the compound values use never come out of a part.
import { describe, expect, it } from 'vitest';
import { actKey, activityKey, keyOf, openActsOf, parseOpenActs, parsePeek, parseRef, peekValueOf, refOf } from '../ActivityKeys';

const ID = 'east.0295c255-8209-7e05-f289-6c3560b1648f:2';
const KEYS = ['812', '812.2', 'grade:abc', 'grade:code-quality@3:12-14', 'a#b,c:d', '50%', 'a b+c&d=e?f', 'x*y', '*2f', 'é'];

/** What the page's router hands back for a value it wrote: the query's encoding, undone once more (wouter's decodeURI) and by URLSearchParams. */
const throughTheLocation = (name: string, v: string) => {
  const qs = new URLSearchParams({ [name]: v }).toString();
  return new URLSearchParams(decodeURI(qs)).get(name);
};

describe('an act in a URL', () => {
  it.each(KEYS)('a peek round-trips an id with ":" and the key %s', (key) => {
    const v = peekValueOf(ID, key);
    expect(v.startsWith('act:')).toBe(true);
    expect(v.split(':')).toHaveLength(3);
    expect(parsePeek(v)).toEqual({ activity: ID, key });
    expect(parsePeek(throughTheLocation('peek', v))).toEqual({ activity: ID, key });
  });

  it.each(KEYS)('an opened-acts value round-trips the key %s beside another', (key) => {
    const refs = [{ activity: ID, key }, { activity: 'a:b.c:3', key: '812.2' }];
    const v = openActsOf(refs);
    expect(v.split(',')).toHaveLength(2);
    expect(parseOpenActs(v)).toEqual(refs);
    expect(parseOpenActs(throughTheLocation('acts', v))).toEqual(refs);
  });

  it('a strip key names an activity or an act by id and key, and no other string', () => {
    for (const key of KEYS) expect(keyOf(actKey(ID, key))).toEqual({ activity: ID, act: key });
    expect(keyOf(activityKey(ID))).toEqual({ activity: ID });
    expect(keyOf('x:nope')).toBeUndefined();
    expect(keyOf('q:1#2')).toBeUndefined();
  });

  it('what is not an escaped pair is not an act (an index form, a raw colon, an empty part)', () => {
    expect(parsePeek('act:abc')).toBeUndefined();
    expect(parsePeek('act:a:b:c')).toBeUndefined();
    expect(parsePeek('act::3')).toBeUndefined();
    expect(parsePeek('step:3')).toBeUndefined();
    expect(parsePeek(null)).toBeUndefined();
    expect(parseRef('a#b#c')).toBeUndefined();
    expect(parseRef('a#')).toBeUndefined();
    expect(parseRef('a#b*zz')).toBeUndefined();
    expect(parseOpenActs('a#1,garbage,')).toEqual([{ activity: 'a', key: '1' }]);
    expect(parseOpenActs(null)).toEqual([]);
  });

  it('two different pairs never share a written form', () => {
    const forms = new Set<string>();
    for (const a of [ID, 'x', 'x:1', '1']) for (const k of KEYS) forms.add(refOf(a, k));
    expect(forms.size).toBe(4 * KEYS.length);
  });
});
