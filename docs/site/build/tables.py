import html
Y, P, N, H, U, T = 'y', 'p', 'n', 'h', 'u', 't'
COLS = ['Arbor', 'LangGraph', 'CrewAI', 'OpenAI Agents SDK', 'Microsoft Agent Framework', 'Google ADK', 'Mastra', 'Letta']

def table(groups, names, corner):
    def cell(v, note, first):
        e = html.escape(note)
        cls = ' class="us"' if first else ''
        if v == 't':
            return f'<td{cls}><span class="tx">{e}</span></td>'
        mark = (f'<i class="v {v}" role="img" aria-label="{names[v]}"></i>' if v in 'ypn'
                else f'<i class="tag-{v}">{"paid" if v == "h" else "n/d"}</i>')
        return f'<td{cls}>{mark}<span class="nt">{e}</span></td>' if e else f'<td{cls}>{mark}</td>'
    rows = []
    for g, rs in groups:
        if g:
            rows.append(f'<tr class="grp"><th scope="colgroup" colspan="{len(COLS) + 1}">{html.escape(g)}</th></tr>')
        for label, cells in rs:
            assert len(cells) == len(COLS), (label, len(cells))
            rows.append('<tr><th scope="row">' + html.escape(label) + '</th>' + ''.join(cell(v, n, i == 0) for i, (v, n) in enumerate(cells)) + '</tr>')
    head = f'<tr><th scope="col" class="corner">{corner}</th>' + ''.join(f'<th scope="col"{" class=\"us\"" if i == 0 else ""}>{html.escape(n)}</th>' for i, n in enumerate(COLS)) + '</tr>'
    return '<table class="mx"><thead>' + head + '</thead><tbody>' + '\n'.join(rows) + '</tbody></table>'

# ----- the two apps, requirement by requirement -----
USE = [('', [
 ('Several signed-in people in one live conversation, each with a role',
  [(Y, 'participants and roles'), (P, 'one thread; your auth filter admits several users (Agent Server)'), (U, 'no users or sessions in the docs'), (N, 'a session id is not an access check'), (N, 'one session per conversation'), (N, 'a session has one user id'), (P, 'a guide: one thread per room, speakers tagged'), (N, 'a conversation has one creator')]),
 ('A message that only one participant can read',
  [(Y, 'addressed to a person or a role'), (N, 'access is per thread'), (U, ''), (N, ''), (P, 'between agents in a group chat, not people'), (U, ''), (U, 'one shared history'), (U, '')]),
 ('Two people, each talking to their own agent, in the same session',
  [(Y, 'an exposed actor per role, an agent per person'), (P, 'several assistants on a thread (Agent Server)'), (U, 'one kickoff starts a run'), (P, 'agents share a session; one starts each run'), (P, 'an endpoint per agent, separate sessions'), (P, 'one root agent per run'), (P, 'messages to an agent\'s thread'), (P, 'many agents, one per conversation')]),
 ('Correct a subagent while it works, and get progress from it',
  [(Y, 'messages both ways'), (P, 'an update restarts the task; poll for status (Agent Server)'), (N, 'delegate and wait, or run to the end'), (N, 'call and return'), (P, 'background tasks, told on completion'), (N, 'call and return'), (P, 'progress and completion; correction not documented'), (P, 'background, told on completion')]),
 ('The sender is told when the receiver has already finished',
  [(Y, 'the message comes back'), (U, ''), (U, ''), (U, ''), (P, 'a finished task can be continued'), (U, ''), (P, 'starts a run, stored or dropped'), (U, '')]),
 ('A customer or campaign above the session, with rules of its own',
  [(Y, 'partitions: many, one at a time, or once'), (N, 'an id your auth code stamps'), (N, 'a memory path, by convention'), (N, 'an id you pass in'), (N, 'a scope key you authorize'), (P, 'app and user ids'), (P, 'a resource id above threads'), (N, 'organizations, cloud only')]),
 ('Memory shared at the scope you choose',
  [(Y, 'reach by audience'), (P, 'namespaces, by convention'), (P, 'path scopes'), (P, 'session history, file memory'), (P, 'providers with a scope key'), (P, 'session, user and app state'), (P, 'thread or resource'), (P, 'per agent; sharing is cloud only')]),
 ('A timed run in one customer\'s context, on your own servers',
  [(P, 'timers in a session; a schedule names one partition'), (P, 'cron on a thread (Agent Server)'), (U, ''), (N, 'bring a scheduler'), (P, 'long waits; no cron found'), (N, 'call it from your own cron'), (Y, 'cron into a thread, best effort'), (P, 'only while a process runs')]),
 ('Several browsers follow one session and get the history back on reconnect',
  [(Y, 'from the first entry'), (P, 'resumable thread stream (Agent Server)'), (N, ''), (N, 'no server'), (P, 'a sample over Redis'), (U, ''), (P, 'subscribe; short replay window'), (P, 'several subscribers; local by default')]),
 ('Finished work survives a crash and is not repeated',
  [(Y, 'one write per step'), (Y, 'finished nodes are kept'), (P, 'per finished task'), (P, 'with Temporal or similar'), (P, 'durable agents; background tasks are lost'), (P, 'tools may run twice'), (P, 'model and tool calls may repeat'), (U, '')]),
 ('Voice, for a caller or a player',
  [(N, 'not built'), (P, 'a documented pattern'), (U, ''), (Y, ''), (P, 'through Foundry'), (Y, 'experimental'), (Y, ''), (U, '')]),
 ('A documented example with several people',
  [(Y, 'four sample apps'), (U, ''), (U, ''), (U, ''), (U, 'group chat is agents only'), (U, ''), (Y, 'a guide and a workshop'), (U, '')]),
])]
USE_NAMES = {'y': 'built in', 'p': 'partly', 'n': 'you build it', 'h': 'paid or hosted only', 'u': 'not documented'}

DETAILS = [
 ('LangGraph',
  'Put both people and the agents on one Agent Server thread, with custom auth to admit them. Use async subagents for the research task, a cron on the thread, and the Store for notes under a customer namespace. You write the role tagging, the private channel for the employee\'s assistant, the relay from that assistant to the front agent, and a customer layer. The Agent Server is a licensed product. On the open library alone you also write the HTTP server, queueing, cron and stream fan-out.',
  'Use one thread per game with resumable streams, and Store namespaces for the sheets. You write player identity and roles, edit rights on sheets, secret messages, and a rule for players who act at the same moment.'),
 ('CrewAI',
  'Use a Flow with persistence for state and restarts, human feedback for the approval, and scoped memory per customer. You write the chat server, sessions and sign-in, participants and roles, the private channel, the staff-to-agent channel, a background worker with progress and corrections, and a scheduler.',
  'CrewAI contributes the game master\'s logic and scoped memory. You write the room service and browser connections, sign-in and sheet permissions, secret delivery, and the loop that turns player input into runs.'),
 ('OpenAI Agents SDK',
  'Use agents with handoffs, a shared session id, approvals through saved run state, and Temporal, DBOS or Dapr for crash safety. You write the chat server and sign-in, participants, a second session for the employee\'s assistant with a relay into the first, the research task as its own durable workflow with progress and corrections, a scheduler, customer memory and stream fan-out.',
  'The SDK provides the agent loop and session history. You write the room server and fan-out, player sign-in, sheets and permissions, secrets, and the ordering of simultaneous input.'),
 ('Microsoft Agent Framework',
  'Use durable agents so sessions survive crashes, request ports for the escalation pause, background agents for research, and a memory provider scoped to the customer. You write the chat front end and sign-in, a conversation with several people and roles, the private channel, the path from the employee\'s assistant to the front agent, progress and corrections, a scheduler and a stream relay.',
  'Use one durable agent session per game. You write the room server, sign-in, sheets, secrets and input ordering. The documentation gives a 1 MB limit on a session\'s state and leaves compaction to you, and weeks of play will reach both.'),
 ('Google ADK',
  'Use a database session service, user-scoped state for the customer, a coordinator with subagents, and your own cron calling the run endpoint. You write a way for staff to take part in the customer\'s session, since a session has one user id. You also write the private channel and relay, a background worker with progress and corrections, guards against tools running twice, stream fan-out and a memory service.',
  'Use one session per game. You write a mapping from many players onto the one user id, sign-in, sheets and permissions, secrets, a room server and input ordering.'),
 ('Mastra',
  'Key the thread on the conversation and tag each speaker from the sign-in. Use signals for the employee\'s assistant to instruct the front agent while it runs, background tasks for research with progress and a completion notice, and a schedule on the customer\'s thread. You write the private channel, the correction path to a running subagent, a customer layer if the thread is keyed on the conversation, tools that are safe to repeat, and handling for missed schedules.',
  'Follow its multi-user threads guide: one thread per room, speaker tags, signals for input at any time, and a subscription per browser. You write sheets with per-player edit rights, secret messages, full-history replay on reconnect, and compaction over weeks.'),
 ('Letta',
  'Letta is now Letta Code and its App Server. Run the two assistants as separate agents there, each with its file memory, background subagents for research and a cron on the conversation. You write sign-in, users and a public entrance, a way for staff to join the customer\'s conversation, the relay between the assistants, progress and corrections, customer memory shared across agents, and a process that stays up for the schedules.',
  'Use one game master agent and one conversation, with every browser subscribed. You write player sign-in and tagging, sheets and permissions, secrets, input ordering and a public entrance.'),
]

# ----- the capability table -----
FEAT = [
 ('Staying alive', [
  ('Finished model and tool calls survive a crash', [(Y, 'every step'), (Y, 'per super-step'), (P, 'per finished task'), (P, 'saved on a pause only'), (P, 'per superstep; finer on Azure'), (P, 'per event; manual resume'), (P, 'beta; may re-bill calls'), (U, '')]),
  ('Another machine resumes, and a lease stops two running at once', [(Y, 'lease with an epoch fence'), (P, 'resumes; no lease documented'), (P, 'resumes; no lease documented'), (P, 'you build the owner check'), (P, 'resumes; no lease documented'), (P, 'row lock, no lease'), (Y, 'claim and write fencing'), (N, 'one server per machine; the lock is yours')]),
  ('Nothing held in memory between messages', [(Y, 'rows only'), (Y, 'loaded per run'), (P, 'your app hosts the resume'), (Y, 'serialized state'), (P, 'process lifetime is yours'), (Y, 'session rows'), (Y, 'state in storage'), (P, 'agents live in the server process')]),
  ('Messages consumed, new state and sends commit as one write', [(Y, 'one transaction'), (N, 'separate writes'), (N, 'best-effort writes'), (N, 'separate writes'), (P, 'state with pending messages'), (N, 'documented as not atomic'), (P, 'each write fenced'), (U, '')]),
  ('Timers and schedules', [(Y, 'delayed sends, cron'), (H, 'cron in the Agent Server'), (U, 'none documented'), (U, 'none documented'), (H, 'Azure Durable Task'), (N, 'an outside scheduler'), (Y, 'cron, best effort'), (P, 'only while a process runs')]),
 ]),
 ('Agents together', [
  ('Several agents in one conversation', [(Y, 'started at run time, inboxes'), (Y, 'calls inside a graph'), (Y, 'crews, delegation'), (P, 'handoffs, agents as tools'), (Y, 'five orchestration patterns'), (Y, 'workflow agents, graphs'), (Y, 'supervisor and subagents'), (P, 'subagents as subprocesses')]),
  ('Agent2Agent (A2A) protocol', [(Y, 'JSON-RPC, as an opt-in composition'), (H, 'in the Agent Server'), (Y, ''), (N, 'no plans stated'), (Y, ''), (Y, 'experimental'), (Y, ''), (U, '')]),
  ('MCP: use servers as tools, and serve agents', [(P, 'client only'), (P, 'client; serving is paid'), (P, 'client'), (P, 'client'), (Y, 'both'), (Y, 'both'), (Y, 'both'), (P, 'client')]),
 ]),
 ('Memory and knowledge', [
  ('Memory across conversations', [(Y, 'scoped notes, lexical'), (Y, 'store with embeddings'), (Y, 'one Memory class'), (P, 'files in a sandbox'), (P, 'providers in preview'), (P, 'in memory only, self-run'), (Y, 'working and semantic'), (P, 'files in git; vectors are cloud')]),
  ('Vector retrieval', [(N, 'lexical search only'), (Y, ''), (Y, ''), (H, 'OpenAI vector stores'), (Y, ''), (H, 'Vertex built-ins'), (Y, ''), (H, 'cloud only')]),
  ('Fork a past run and continue it', [(Y, 'any ledger position'), (Y, 'any checkpoint'), (Y, ''), (P, 'history only'), (Y, 'any checkpoint'), (P, 'rewind, no fork'), (P, 're-run from a step'), (P, 'conversation fork')]),
 ]),
 ('People and modalities', [
  ('Pause for a person, across a restart', [(Y, 'held calls, approvals'), (Y, ''), (Y, ''), (Y, ''), (Y, ''), (P, 'limits with database sessions'), (Y, ''), (P, 'while the runtime is up')]),
  ('Voice and realtime', [(N, 'images in only'), (P, 'a documented pattern'), (P, 'images only'), (Y, ''), (P, 'through Foundry'), (Y, 'experimental'), (Y, ''), (U, 'images in')]),
  ('A sandbox for running code', [(P, 'programs over its own tools; a local workspace shell'), (P, 'third party'), (P, 'third party'), (Y, ''), (P, 'provider side'), (Y, ''), (Y, ''), (H, 'cloud sandboxes')]),
  ('Typed final output', [(Y, 'checked against a schema, retried'), (Y, ''), (Y, ''), (Y, ''), (Y, ''), (Y, ''), (Y, ''), (U, '')]),
 ]),
 ('Operating', [
  ('A hard spend cap', [(Y, 'exact, in the commit'), (P, 'call counts only'), (P, 'iterations and time'), (P, 'turn count only'), (U, 'reporting only'), (P, 'call count only'), (P, 'dollars, approximate'), (P, 'step limit only')]),
  ('OpenTelemetry tracing', [(Y, ''), (P, 'through the LangSmith SDK'), (P, 'to CrewAI\'s service'), (P, 'an outside package'), (Y, ''), (Y, ''), (Y, ''), (U, '')]),
  ('Evals, monitors and experiments', [(Y, 'evals as predicates over real sessions and copies; monitors, experiments, benchmarks'), (P, 'judges; datasets are paid'), (P, 'grading on the platform'), (N, 'none in the SDK'), (Y, ''), (Y, ''), (Y, ''), (Y, 'a separate package')]),
  ('End users, roles and what each may read', [(Y, 'participants, roles'), (H, ''), (H, ''), (N, 'left to the app'), (H, 'Foundry'), (P, 'user ids, tool auth'), (P, 'auth open, roles licensed'), (H, '')]),
  ('Pin a running conversation to its version, and split traffic', [(Y, ''), (P, 'platform revisions'), (H, 'deploy and rollback'), (N, ''), (H, 'versions, no split'), (U, ''), (P, 'versions, no split'), (N, '')]),
  ('An operator UI you can host yourself', [(Y, 'in the binary'), (P, 'Studio needs LangSmith'), (H, ''), (N, ''), (P, 'a dev sample'), (P, 'dev only'), (Y, 'Studio'), (H, 'terminal UI locally')]),
 ]),
 ('Reach and maturity', [
  ('Languages for writing agents', [(T, 'TypeScript, no npm imports'), (T, 'Python, TypeScript'), (T, 'Python'), (T, 'Python, TypeScript'), (T, 'Python, .NET'), (T, 'Python, TypeScript, Go, Java, Kotlin'), (T, 'TypeScript'), (T, 'TypeScript')]),
  ('Model providers', [(P, 'three wire formats'), (Y, 'broad'), (Y, 'broad'), (Y, 'broad'), (Y, 'broad'), (Y, 'broad'), (Y, 'broad'), (Y, 'broad')]),
  ('Licence', [(T, 'MIT'), (T, 'MIT; the server is proprietary'), (T, 'MIT'), (T, 'MIT'), (T, 'MIT'), (T, 'Apache 2.0'), (T, 'Apache 2.0, some enterprise parts'), (T, 'Apache 2.0')]),
  ('Maturity', [(T, 'pre-release, one maintainer'), (T, '1.x since Oct 2025'), (T, '1.x'), (T, '0.x'), (T, '1.x since Apr 2026'), (T, '2.x'), (T, '1.x since Jan 2026'), (T, '0.x; rebuilt in 2026')]),
  ('GitHub stars, roughly', [(T, 'private'), (T, '44k'), (T, '60k'), (T, '30k'), (T, '14k'), (T, '22k'), (T, '29k'), (T, '4k new, 25k old')]),
  ('A managed cloud', [(T, 'none'), (T, 'LangSmith Deployment'), (T, 'CrewAI AMP'), (T, 'none for SDK agents'), (T, 'Foundry Agent Service'), (T, 'Agent Runtime'), (T, 'Mastra Platform'), (T, 'Letta Cloud')]),
 ]),
]
FEAT_NAMES = {'y': 'yes', 'p': 'partial', 'n': 'no', 'h': 'paid or hosted only', 'u': 'not documented'}
