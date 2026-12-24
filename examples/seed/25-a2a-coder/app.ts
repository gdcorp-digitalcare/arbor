// Seed 25, an Agent2Agent coding agent (docs/2026-11-07-design-a2a.md; docs/2026-11-09-design-coding-tools.md).
// An A2A client sends a task, a repository alias and an instruction, and gets back a reviewed change on a
// branch. Three roles do the work:
//
//   - the foreman is the task root: a plain actor with the task behavior, a state machine in code, so the
//     rounds, the limit and the order of the push are not a model's judgement. It spawns the other two,
//     reads their typed replies, keeps the diff as an artifact and moves the task's state;
//   - the worker is an agent on the model role `fast` (a small local model) with the workspace's ws_ tools
//     on its own clone of the repository: it changes the code, shows its diff and replies;
//   - the reviewer is an agent on the model role `review` with no tools at all, so it can neither change
//     nor push: it reads the instruction, the diff and the worker's summary and replies approve or findings.
//
// The loop: worker, then reviewer; findings go back to the worker for another round, at most max_rounds
// (default 3, never more than 5), then the task fails with the findings and nothing is pushed. When the
// reviewer approves, the foreman tells the worker to commit and push; the worker's ws_push is an approval
// addressed to its parent (settings.yaml), so the foreman is told, and the task moves to `input-required` with
// the push as its question. The A2A client's next message ("approve" or "reject", or a data part
// { approve, note? }) is the decision; the foreman passes it on (docs/2026-12-19-design-child-holds.md).
// Settings map the two roles to models and cap what one task may spend (settings.yaml).
// It builds on 21-a2a (the composition), 22-coding (the workspace) and 19-typed-reply (a reply that is a value).
import { relay as holdsRelay } from 'arbor:relay';
import { a2a, actor, agent, bundle, isMessage, relayHolds, workspace, type JsonObject } from '@arbor/sdk';

const defaultRounds = 3;
const maxRoundsLimit = 5;

type Finding = { file: string; line?: number; issue: string };

// The worker's result. A round's reply carries the diff for the foreman to keep and show the reviewer;
// the reply after the push carries the branch and the commit and an empty diff.
const workResult: JsonObject = {
  type: 'object',
  properties: {
    summary: { type: 'string' },
    files: { type: 'array', items: { type: 'string' } },
    diff: { type: 'string' },
    branch: { type: 'string' },
    commit: { type: 'string' },
  },
  required: ['summary', 'files', 'diff'],
  additionalProperties: false,
};

const verdict: JsonObject = {
  type: 'object',
  properties: {
    approve: { type: 'boolean' },
    findings: {
      type: 'array',
      items: {
        type: 'object',
        properties: { file: { type: 'string' }, line: { type: 'integer' }, issue: { type: 'string' } },
        required: ['file', 'issue'],
        additionalProperties: false,
      },
    },
  },
  required: ['approve', 'findings'],
  additionalProperties: false,
};

type WorkResult = { summary: string; files: string[]; diff: string; branch?: string; commit?: string };
type Verdict = { approve: boolean; findings: Finding[] };

const worker = agent('worker', {
  model: 'fast',
  instructions:
    'You change code in a repository for a task you are given. The workspace named repo is already open on it: use the ws_ tools ' +
    'on that workspace only, and never spawn another workspace or any other agent (the spawn tool is refused to you). ' +
    '(ws_grep, ws_outline and ws_read to look, ws_edit to change, ws_shell to run the checks the repository has). ' +
    'Make the smallest change that does what the instruction says. Do not commit and do not push until you are told the review APPROVED. ' +
    'When the change is made, call ws_diff and reply with a JSON object: summary (what you changed and why, two or three sentences), ' +
    'files (the paths you changed) and diff (the text ws_diff gave, unchanged). ' +
    'When you are told the review has APPROVED: commit with a message that says what changed and why (ws_commit), push the branch (ws_push; ' +
    'it waits for the caller to approve, so call it once and wait), read ws_status, and reply with summary, files, an empty diff, branch (the branch ws_status shows) ' +
    'and commit (the head ws_status shows). When you are given findings, fix each one and answer as for a first round.',
})
  .reply<WorkResult>(workResult, { retries: 2 })
  .subagents(workspace)
  .hooks({
    // The workspace is opened here, not by the model: the caller's branch name reaches it, which the spawn tool cannot carry.
    // The worker is spawned with no task, so this boot runs no turn; the foreman's first message is the turn, after the workspace is spawned.
    boot: (ctx) => {
      const first = ctx.messages.find((m) => m.kind === 'boot');
      const args = ((first?.payload ?? {}) as { repo?: string; branch?: string });
      if (args.repo) ctx.spawn(workspace, args.branch ? { repo: args.repo, branch: args.branch } : { repo: args.repo }, { name: 'repo' });
    },
  });

const reviewer = agent('reviewer', {
  model: 'review',
  instructions:
    'You review a change another engineer made, from its diff alone: you have no tools and cannot change anything. ' +
    'You are given the instruction, the engineer\'s summary and the diff. Approve when the diff does what the instruction asks, ' +
    'is correct, and breaks nothing you can see. Otherwise list findings, each the file, the line when you know it, and the one thing to fix. ' +
    'Do not ask for style changes or extras the instruction did not ask for. ' +
    'ALWAYS answer with the JSON object and nothing else, never prose: approve (true or false) and findings (empty when you approve). ' +
    'When you refuse the request or cannot judge the diff, answer approve false with a finding that says why.',
})
  .reply<Verdict>(verdict, { retries: 2 });

type Foreman = {
  phase: 'new' | 'working' | 'reviewing' | 'pushing';
  round: number;
  max: number;
  instruction: string;
  repo: string;
  branch: string;
  worker: string;
  reviewer: string;
  diff: string;
  summary: string;
  files: string[];
  findings: Finding[];
  // the caller's reason when they refused the push ('' when they did not)
  refused: string;
};

const fresh: Foreman = { phase: 'new', round: 0, max: defaultRounds, instruction: '', repo: '', branch: '', worker: '', reviewer: '', diff: '', summary: '', files: [], findings: [], refused: '' };

// The data part of the task message: the one object, or the first of a list.
function requestOf(body: { text?: string; data?: unknown }): Record<string, unknown> {
  const d = Array.isArray(body.data) ? body.data[0] : body.data;
  return d !== null && typeof d === 'object' && !Array.isArray(d) ? (d as Record<string, unknown>) : {};
}

const aliasRe = /^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$/;
const branchRe = /^[A-Za-z0-9][A-Za-z0-9._\/-]{0,99}$/;

function findingsText(fs: Finding[]): string {
  return fs.map((f) => `- ${f.file}${f.line ? ':' + f.line : ''} ${f.issue}`).join('\n');
}

function workerBrief(s: Foreman): string {
  const head = `ROUND ${s.round} of ${s.max}.`;
  if (s.round === 1) return `${head} Instruction: ${s.instruction}`;
  return `${head} The reviewer found these problems with your last change; fix each one, then answer as before.\n${findingsText(s.findings)}\nInstruction: ${s.instruction}`;
}

function reviewBrief(s: Foreman): string {
  return `ROUND ${s.round} of ${s.max}.\nINSTRUCTION: ${s.instruction}\nTHE ENGINEER'S SUMMARY: ${s.summary}\nFILES: ${s.files.join(', ')}\nDIFF:\n${s.diff}`;
}

// The worker's push waits for a person. This code is the authority over it: what the foreman passes to relay.answer decides
// the push. Here the decision is the A2A client's message and nothing else; code that built the decision from a model's
// output would let a model approve its own push. The foreman is told of it, asks the A2A client, and answers the worker's
// hold with the client's decision (arbor:relay: its answerer is this actor, so no other actor's hold is its).
const relay = relayHolds({ answer: (a) => holdsRelay.answer(a), hold: (a) => holdsRelay.hold(a) });

const foreman = actor('foreman', { state: { ...fresh } as unknown as Record<string, never> })
  .artifacts(['diff'], { write: ['diff'] })
  .subagents(worker, reviewer)
  .a2aTask({ onCancel: async (ctx) => { await relay.denyAll(ctx, 'the task was canceled'); return true; } })
  .receive(async (ctx, batch) => {
    const s = ctx.state as unknown as Foreman;
    for (const m of batch) {
      if (ctx.task.state === 'completed' || ctx.task.state === 'failed' || ctx.task.state === 'rejected' || ctx.task.state === 'canceled') return;

      // A child's push waiting for a person: the task asks the client; the client's reply decides it.
      if (await relay.told(ctx, m)) continue;
      const decided = await relay.answered(ctx, m);
      if (decided) {
        if (decided !== true && !decided.approved) s.refused = decided.note ?? 'the caller refused the push';
        continue;
      }

      // A child that ended without the reply the loop waits for (parked after a reply that broke its schema, crashed,
      // closed): the foreman is told by a child_event and fails the task, saying which agent.
      if (m.type === 'child_event') {
        const ev = m.body as { child?: string; event?: string; exit_reason?: string; error?: string };
        const isWorker = ev.child === s.worker;
        const isReviewer = ev.child === s.reviewer && s.phase === 'reviewing';
        if ((isWorker || isReviewer) && s.phase !== 'new') {
          if (s.diff !== '') await ctx.task.artifact({ kind: 'diff', name: 'diff', content: s.diff });
          const detail = [ev.event, ev.exit_reason, ev.error].filter((x) => x).join(': ').slice(0, 300);
          ctx.task.fail(`The ${isWorker ? 'worker' : 'reviewer'} gave no usable reply (${detail}); nothing was pushed.`);
          return;
        }
        continue;
      }

      if (m.type === 'cap_reached') {
        ctx.task.fail('The task stopped at its spend cap before the review finished; nothing was pushed.');
        return;
      }

      // The task's request: the first user message, a text and a data part { repo, branch?, instruction, max_rounds? }.
      if (isMessage(m, 'user_msg')) {
        if (s.phase !== 'new') continue;
        const req = requestOf(m.body as { text?: string; data?: unknown });
        const repo = req.repo;
        if (typeof repo !== 'string' || !aliasRe.test(repo)) {
          ctx.task.reject('The data part must name repo, an alias of the environment\'s repositories (never a URL).');
          return;
        }
        const instruction = typeof req.instruction === 'string' && req.instruction.trim() !== '' ? req.instruction : (m.body.text ?? '').trim();
        if (instruction === '') {
          ctx.task.reject('There is no instruction: say what to change in the text, or in the data part\'s instruction.');
          return;
        }
        let branch = '';
        if (req.branch !== undefined) {
          if (typeof req.branch !== 'string' || !branchRe.test(req.branch) || req.branch.includes('..')) {
            ctx.task.reject('branch is a plain branch name.');
            return;
          }
          branch = req.branch;
        }
        let max = defaultRounds;
        if (req.max_rounds !== undefined) {
          if (typeof req.max_rounds !== 'number' || !Number.isInteger(req.max_rounds) || req.max_rounds < 1) {
            ctx.task.reject('max_rounds is a whole number from 1 to ' + maxRoundsLimit + '.');
            return;
          }
          max = Math.min(req.max_rounds, maxRoundsLimit);
        }
        Object.assign(s, { ...fresh, phase: 'working', round: 1, max, instruction, repo, branch });
        const h = ctx.spawn(worker, { repo, ...(branch ? { branch } : {}) }, { name: 'worker', summary: 'changes the code' });
        s.worker = h.id;
        ctx.send(h.id, 'user_msg', { text: workerBrief(s) });
        continue;
      }

      if (m.type !== 'child_report') continue;
      const body = m.body as { text?: string; value?: unknown };

      if (m.from === s.worker) {
        const v = body.value as WorkResult | undefined;
        if (v === undefined) {
          ctx.task.fail('The worker gave no result: ' + (body.text ?? '').slice(0, 300));
          return;
        }
        if (s.phase === 'pushing') {
          if (s.refused !== '') {
            await ctx.task.artifact({ kind: 'diff', name: 'diff', content: s.diff });
            ctx.task.fail('The push was refused (' + s.refused + '); nothing was pushed.');
            return;
          }
          if (!v.commit || !v.branch) {
            await ctx.task.artifact({ kind: 'diff', name: 'diff', content: s.diff });
            ctx.task.fail('The reviewer approved but the branch was not pushed: ' + v.summary);
            return;
          }
          await ctx.task.complete([
            { kind: 'diff', name: 'diff', content: s.diff },
            { text: s.summary, name: 'summary' },
            { data: { branch: v.branch, commit: v.commit, rounds: s.round, verdict: 'approved', files: s.files }, name: 'result' },
          ]);
          return;
        }
        if (s.phase !== 'working') continue;
        s.summary = v.summary;
        s.files = v.files;
        s.diff = v.diff;
        s.phase = 'reviewing';
        if (s.reviewer === '') {
          s.reviewer = ctx.spawn(reviewer, { task: reviewBrief(s) }, { name: 'reviewer', summary: 'reviews the diff' }).id;
        } else {
          ctx.send(s.reviewer, 'user_msg', { text: reviewBrief(s) });
        }
        continue;
      }

      if (m.from === s.reviewer && s.phase === 'reviewing') {
        const v = body.value as Verdict | undefined;
        if (v === undefined) {
          ctx.task.fail('The reviewer gave no verdict: ' + (body.text ?? '').slice(0, 300));
          return;
        }
        if (v.approve) {
          s.phase = 'pushing';
          ctx.send(s.worker, 'user_msg', { text: 'The review APPROVED. Commit your change, push the branch, and report the branch and the commit.' });
          continue;
        }
        s.findings = v.findings;
        if (s.round >= s.max) {
          await ctx.task.artifact({ kind: 'diff', name: 'diff', content: s.diff });
          ctx.task.fail(`Not approved after ${s.round} rounds; nothing was pushed. The last findings:\n${findingsText(v.findings)}`);
          return;
        }
        s.round += 1;
        s.phase = 'working';
        ctx.send(s.worker, 'user_msg', { text: workerBrief(s) });
      }
    }
  });

// The conversation: what each of its tasks did, as the task_event messages told it.
const coder = actor('coder', { state: { tasks: {} as Record<string, string> } })
  .participants(['customer'])
  .describe({
    summary: 'Coding agent',
    description: 'Makes a change to a repository the environment names, has it reviewed by a second model, and pushes it to a branch once a person approves the push. Send a text and a data part { repo, branch?, instruction, max_rounds? }.',
    tags: ['code', 'review'],
    examples: ['Fix Add in calc.go: it subtracts instead of adding'],
  })
  .receive((ctx, batch) => {
    for (const m of batch) {
      if (m.type !== 'task_event') continue;
      const ev = m.body as { task: string; state: string };
      (ctx.state.tasks as Record<string, string>)[ev.task] = ev.state;
    }
  });

const desk = a2a({ context: coder, task: foreman });

export default bundle({
  app: 'seed-a2a-coder',
  roots: [...desk.roots],
  models: {
    fast: { description: 'the worker: a small, cheap model that holds tool calls' },
    review: { description: 'the reviewer: a careful model that reads a diff' },
  },
  session: { roles: { customer: { max: 1, principal: true, may: ['artifacts.read'] } }, exposed: [...desk.exposed] },
  uses: {
    artifacts: { kinds: { diff: { description: 'a change as a unified diff', mime: 'text/x-diff' } } },
    coding: {},
  },
});
