// The quality app (docs/2026-11-08-design-eval-v2.md §4): Arbor's own app of the agents the quality module
// drives. Every node publishes it at boot as app `arbor-quality` (`--no-quality-app` leaves it
// out). Two roots:
//
// - `user`, the simulated user: a case whose feed is `simulated` opens a replay of this app per
//   cell, tells the user its persona, its goal and the conversation so far, then relays its
//   replies to the agent under test as the participant's messages and the agent's replies back,
//   until the user calls its one tool, `done`, the case's turn limit or the case's until.
//
// - `grader`, the judge of an eval (docs/2026-11-08-design-eval-v2.md §4): grading a moment of a ledger, the
//   quality module opens a session of this app at it and feeds it one message (the eval's rubric,
//   the score names it must answer, and the session's ledger up to the moment's end with the part
//   to judge marked); its answer is the named scores, each from 0 to 1, of its one `score` call.
//
// Every answer is a recorded call, shaped by the tool's schema, never a reply's prose the run
// would have to parse.
import { agent, bundle, fromPrompt } from '@arbor/sdk';

/** Named scores from 0 to 1 of the part of a ledger an eval grades, against its rubric. */
const grader = agent('grader', { instructions: fromPrompt('grader'), model: 'quality' })
  .wake('chat')
  .tool({
    name: 'score',
    description:
      'Records your scores of the part to judge against the rubric. Call it exactly once: scores holds each score ' +
      'the message names (and any other the rubric asks for), by name, from 0 (fails the rubric) to 1 (meets it ' +
      'fully); reason is one sentence saying why.',
    params: {
      type: 'object',
      properties: {
        scores: {
          type: 'object',
          description: 'each named score, from 0 (fails the rubric) to 1 (meets it fully)',
          additionalProperties: { type: 'number', minimum: 0, maximum: 1 },
        },
        reason: { type: 'string', description: 'one sentence: why these scores' },
      },
      required: ['scores', 'reason'],
    },
    handler: () => ({ ok: true }),
  });

/** A person with a persona and a goal, one message at a time, until the goal is met or given up. */
const user = agent('user', { instructions: fromPrompt('user'), model: 'quality' })
  .wake('chat')
  .tool({
    name: 'done',
    description:
      'Ends the conversation. Call it exactly once, when the goal is met ("met") or plainly cannot be ("given_up"), ' +
      'with one sentence saying why; then reply in one sentence as the person would.',
    params: {
      type: 'object',
      properties: {
        outcome: { type: 'string', enum: ['met', 'given_up'], description: 'met: the goal is met; given_up: it cannot be' },
        reason: { type: 'string', description: 'one sentence: why' },
      },
      required: ['outcome', 'reason'],
    },
    handler: () => ({ ok: true }),
  });

export default bundle({
  app: 'arbor-quality',
  roots: [user, grader],
  // The quality module opens each session at its own root (the module is Arbor's own: it may reach
  // an internal root too). The two are exposed, so an operator may open one to try it; each admits
  // the one role, user, which the settings give to employees and the platform.
  session: { exposed: [user, grader] },
  // No mapping ships: unmapped, the role runs on the node's --model.
  models: { quality: { description: 'grades an eval\'s moments, or plays a case\'s simulated user' } },
});
