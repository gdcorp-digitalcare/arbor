// Seed 20, a relay (docs/scripting.md "Relays"; docs/model.md §3.6 "The
// relay"): a lobby where two customers and the staff talk, and the relay
// itself decides who reads each message. A relay is an actor whose receive
// the SDK ships: it re-emits each message it receives to the audience the
// message calls for. A text is for everyone, a note for the staff alone, a
// whisper for the one participant it names. A coach agent hears the whole
// lobby (a reader), keeps a running summary in its state and, when it has
// something to tell the staff, posts a note into the lobby (a writer); it
// never hears its own note back. A desk agent opens a breakout for one
// customer and one employee when the employee asks, closes it on /done and
// keeps the breakout's summary; what the two say there, only the two read. The seed builds on 11-participants (two
// roles) and 17-router (a peer edge between roots).
import { agent, bundle, relay, type AnyMessage, type JsonObject } from '@arbor/sdk';

// New: a reader and a writer of the lobby. The coach's turn sees each
// re-emitted entry as a wiretap message (what was said, of what kind, by
// whom). One model call folds what it heard into a one-line running
// summary, kept in its state; a line beginning "NOTE: " goes to the staff
// as a note in the lobby. The coach answers its line too: it is no exposed
// root, so its reply reaches no participant (only its own outbox, which
// the ledger keeps); the staff read its words through the lobby.
const coachPrompt =
  'You coach the support staff of a small web host. You hear everything said in the lobby, ' +
  'customers and staff alike. Answer with one line only: a running summary of the conversation ' +
  'so far, in your own words. When a customer is upset or asks for money back, begin the line with ' +
  '"NOTE: " and say what the staff should do.';

const coach = agent('coach')
  .wake('chat')
  .hooks({
    beforeTurn: async (ctx) => {
      const state = ctx.agent.state as JsonObject;
      const heard: string[] = [];
      for (const m of ctx.messages) {
        if (m.kind !== 'wiretap') continue;
        const tap = m.payload as { kind: string; payload: { text?: string; from?: { role?: string; definition?: string } } };
        heard.push(`[${tap.kind} from ${tap.payload.from?.role ?? tap.payload.from?.definition ?? 'someone'}] ${tap.payload.text ?? ''}`);
      }
      if (heard.length === 0) return ctx.answer('');
      const line = (await ctx.llm.text(`${coachPrompt}\n\nSummary so far: ${state['summary'] ?? '(nothing yet)'}\n\nJust said:\n${heard.join('\n')}`)).trim();
      ctx.setState({ ...state, summary: line });
      if (line.startsWith('NOTE: ')) ctx.send('lobby', 'note', { text: line.slice('NOTE: '.length) });
      return ctx.answer(line);
    },
  });

// New: the lobby, a root relay. Each kind declares its audience; the
// default hooks take every declared kind and re-emit it as it came, with who
// said it and the message it was.
const lobby = relay('lobby', {
  roles: ['customer', 'employee'],
  messages: {
    text: {},
    note: { for: { role: 'employee' } },
    whisper: { for: { participant: 'to' } },
  },
  readers: [coach],
  writers: [coach],
});

// New: a relay a parent spawns. Its boot input names its two members; its
// admit hook takes only their messages; its audience hook answers the
// members as a list, so each message is re-emitted once per member (and
// never to the one who said it, who has their own post): a participant who
// reads the desk and is no member reads nothing of the breakout. The text
// kind's "everyone" would be every participant who reads the desk. Its
// summary is what the desk receives when it closes the breakout.
const breakout = relay('breakout', {
  roles: ['customer', 'employee'],
  messages: { text: {} },
  state: { members: [] as string[], said: 0 },
}).hooks({
  boot: (ctx, input) => {
    ctx.state.members = ((input as { members?: string[] } | null)?.members ?? []).slice();
  },
  admit: (ctx, m) => ('participant' in m.from && ctx.state.members.includes(m.from.participant) ? undefined : false),
  audience: (ctx) => ctx.state.members.map((participant) => ({ participant })),
  onMessage: (ctx) => {
    ctx.state.said += 1;
  },
  summary: (ctx) => ({ messages: ctx.state.said, members: ctx.state.members }),
});

// An employee's command to the desk: '/breakout' (with the first customer,
// or '/breakout p2' naming one) or '/done'.
const command = (ms: AnyMessage[]): { cmd: string; arg: string; by: string } | undefined => {
  for (const m of ms) {
    if (m.kind !== 'user_msg' || m.speaker?.role !== 'employee') continue;
    const [cmd = '', arg = ''] = m.payload.text.trim().split(/\s+/);
    if (cmd === '/breakout' || cmd === '/done') return { cmd, arg, by: m.speaker.participant };
  }
  return undefined;
};

const desk = agent('desk', {
  instructions: 'You are the front desk of a small web host. Answer briefly and kindly.',
})
  .wake('chat')
  .participants(['customer', 'employee'])
  .subagents(breakout)
  .hooks({
    // the breakout's summary, on its close: kept in the desk's state
    report: (ctx) => {
      for (const m of ctx.messages) {
        if (m.kind !== 'child_report') continue;
        ctx.setState({ ...(ctx.agent.state as JsonObject), breakout: null, last_breakout: (m.payload as { value?: never }).value ?? null });
      }
    },
    beforeTurn: (ctx) => {
      const state = ctx.agent.state as JsonObject;
      const c = command(ctx.messages);
      if (c?.cmd === '/breakout') {
        const customer = c.arg !== '' ? c.arg : ctx.participants.find((p) => p.role === 'customer')?.id;
        if (!customer) return ctx.answer('There is no customer to talk to.');
        const child = ctx.spawn('breakout', { members: [customer, c.by] }, { name: 'breakout', summary: 'A private word with ' + customer });
        ctx.setState({ ...state, breakout: child.id });
        return ctx.answer('Breakout open for ' + customer + ': post to ' + child.id + '.');
      }
      if (c?.cmd === '/done') {
        if (typeof state['breakout'] !== 'string') return ctx.answer('No breakout is open.');
        ctx.terminate(state['breakout']);
        return ctx.answer('Closing the breakout.');
      }
      // a batch with no message from a person (the breakout's report) needs no words
      if (!ctx.messages.some((m) => m.kind === 'user_msg')) return ctx.answer('');
    },
  });

export default bundle({
  app: 'seed-relay',
  roots: [lobby, coach, desk],
  // Two customers and the staff; a customer opens the session. The lobby and
  // the desk are exposed; the coach is internal (it advises the desk).
  session: { roles: { customer: { max: 2, principal: true }, employee: { max: 3 } }, exposed: [lobby, desk] },
});
