// Who an actor acts for and whom a step acted for, mapped (docs/console-handoff.md
// "Principals: who an actor acts for", "Connections, N3" credentialed records).
// The fixture, principal-acted-for.json, is hand-made in the handoff's shapes:
// the node's apps bind no actor to a participant and hold no connection, so no
// view it sends has a participant principal or an acted_for. It holds the
// overview's participant (its id, subject and name), three principals, a row's
// acted_for (subjects) and a step's entries as recorded (a tool result's
// arbor.acted_for, a recorded call's acted_for, an arbor:http exchange with its
// connection, an mcp.call event's fields under the app's token).
import { describe, expect, it } from 'vitest';
import fixture from '../__fixtures__/principal-acted-for.json';
import { principalOf } from '../words';
import { credentialedIn } from '../ledger';
import { actedLines } from '../../../pages/session/LedgerStep';
import type { WireActor } from '../wire';

const people = new Map(fixture.participants.map((p) => [p.id, p.name]));
const P = fixture.principals as Record<string, WireActor['principal']>;

describe('an actor\'s principal', () => {
  it('a bound actor names its participant by the session\'s participants\' name, never the subject', () => {
    expect(principalOf(P['bound'], people)).toEqual({ kind: 'participant', participant: 'p1', name: 'Ana' });
    expect(JSON.stringify(principalOf(P['bound'], people))).not.toContain('ana@example.com');
  });

  it('where the view carries no participants (the topology\'s, the actor\'s), the participant\'s id alone', () => {
    expect(principalOf(P['bound'])).toEqual({ kind: 'participant', participant: 'p1' });
    expect(principalOf(P['unnamed'], people)).toEqual({ kind: 'participant', participant: 'p9' });
  });

  it('the app\'s, and none where the wire says none', () => {
    expect(principalOf(P['app'], people)).toEqual({ kind: 'app' });
    expect(principalOf(undefined, people)).toBeUndefined();
  });
});

describe('a step\'s credentialed records', () => {
  const got = credentialedIn(fixture.recorded, fixture.row_acted_for).credentialed!;

  it('each entry that acted for someone or carried a connection, never a token', () => {
    expect(got).toEqual([
      { kind: 'call', actedFor: 'ana@example.com' },
      { kind: 'call', what: 'http.request', actedFor: 'ana@example.com' },
      { kind: 'http.exchange', what: 'jira', actedFor: 'ana@example.com', connection: 'atlassian', holder: 'participant' },
      { kind: 'mcp.call', what: 'search', connection: 'atlassian', holder: 'app' },
    ]);
  });

  it('in the drawer\'s words, each once: acted for whom through which connection', () => {
    expect(actedLines(got)).toEqual(['acted for ana@example.com through atlassian', "through atlassian (the app's)"]);
  });

  it('the row\'s acted_for alone, when the entries say no more', () => {
    expect(credentialedIn([], ['ana@example.com'])).toEqual({ credentialed: [{ kind: 'call', actedFor: 'ana@example.com' }] });
    expect(credentialedIn(undefined)).toEqual({});
  });
});
