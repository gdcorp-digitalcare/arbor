// Seed 23, connections (docs/scripting.md "Connections", "Principals";
// docs/2026-11-10-design-connections.md §9 N4): a team desk where each person's own
// assistant reads their own Jira through Atlassian's remote MCP server, with
// their own authorization. The app declares the connection by its own name,
// jira; the environment's recipe atlassian-mcp says how Atlassian
// authorizes; the node's tools file names the server. Nobody's token reaches
// the code, the model or the ledger. It builds on 12-instances (a root per
// participant) and 17-router (a plain actor with a peer edge).
import { actor, agent, bundle, isMessage } from '@arbor/sdk';

// Each person's own assistant: one row per participant, made the first time
// they post to it (POST /v1/apps/{app}/sessions/{id}/roots/worker/messages), acting for
// that person (its principal). Its MCP calls carry that person's token, and
// only theirs: before they connect, a call holds with the link to connect.
const worker = agent('worker', {
  instructions:
    "You are one person's own Jira assistant. You act for this person alone, with their own Atlassian account, " +
    'through the jira tools. When asked about their work or their issues, search their open issues with ' +
    'jira.searchJiraIssuesUsingJql and the JQL "assignee = currentUser() AND statusCategory != Done ORDER BY updated DESC" ' +
    '(if the tool asks for a cloudId, call jira.getAccessibleAtlassianResources first and use the first site). ' +
    'If the only jira tool you have is jira.connect, call it: it waits until the person connects their account. ' +
    'Answer with how many open issues they have, then each key and summary on its own line. Never invent an issue.',
})
  .instance('participant')
  .principal('opener')
  .participants(['user'])
  .tools('jira.*');

const CHECKIN = 'Scheduled check-in: how many Jira issues are assigned to you and not done? List their keys.';

// The shared desk, acting for the app (no one's connection): it greets a
// person and routes what they say to their own assistant; woken by the
// check-in schedule (a message from outside, no person), it asks each
// present person's assistant for their open issues.
const desk = actor('desk', { state: { checkins: 0 } })
  .participants(['user'])
  .receive(async (ctx, batch) => {
    for (const m of batch) {
      if (!isMessage(m, 'user_msg')) continue;
      const text = String((m.body as { text?: unknown }).text ?? '');
      if (m.sender.principal === 'participant') {
        const p = m.sender.participant;
        try {
          // a send reaches an open instance only; it never makes one
          ctx.send(`worker[${p}]`, 'user_msg', { text });
          ctx.emit('reply', { text: `Sent to your own assistant, worker[${p}]: it answers you alone.` });
        } catch {
          ctx.emit('reply', {
            text: `Hello ${p}. Your own Jira assistant is the worker root: post to it once ` +
              '(it opens just for you), connect your Atlassian account when it asks, and I can route to it after.',
          });
        }
        continue;
      }
      // the schedule's post: no participant sent it
      const present = new Set(ctx.participants.map((x) => x.id));
      let asked = 0;
      for (const w of await ctx.instances(worker)) {
        if (!present.has(w.key)) continue;
        ctx.send(`worker[${w.key}]`, 'user_msg', { text: CHECKIN });
        asked++;
      }
      ctx.state.checkins += 1;
      ctx.emit('reply', { text: `Check-in ${ctx.state.checkins}: asked ${asked} assistant(s).` });
    }
  });

export default bundle({
  app: 'seed-connections',
  roots: [desk, worker],
  // One role, any number of people up to four; whoever opens the session is
  // its principal role's first member (p1), each join the next.
  session: {
    roles: { user: { max: 4, principal: true } },
    // one running session per team, so the check-in reaches it; the team is
    // the caller's token's partition claim (arbor admin token --partition n4)
    partition: { by: 'team', mode: 'one', from: 'identity.partition' },
    exposed: [desk, worker],
  },
  inputs: { team: 'string' },
  peers: [{ from: desk, to: worker }],
  uses: {
    connections: {
      // each person's own (as: participant, the default); the recipe is the
      // environment's: atlassian-mcp, Atlassian's remote MCP server. The
      // scopes are the MCP server's read and search permission groups: with
      // none declared, Atlassian grants its defaults (twenty in the live
      // test, write among them)
      jira: { provider: 'atlassian-mcp', scopes: ['read:jira:agent-interface', 'search:jira:agent-interface'] },
    },
  },
  schedules: {
    checkin: { text: 'check in', description: "ask each present person's assistant for their open issues", root: desk },
  },
});
