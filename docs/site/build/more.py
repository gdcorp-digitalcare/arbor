# The sections added on 5 November: streaming, plain actors, Postgres and
# scale, Temporal, agent-first, the reworked "between messages", and the nav.
import html

def build(h):
    box, arr, poly, lbl, svg, F, S, P, SHOT, pre, G, FP = (h[k] for k in ('box', 'arr', 'poly', 'lbl', 'svg', 'F', 'S', 'P', 'SHOT', 'pre', 'G', 'FP'))
    out = {}

    # ---------------- a turn and its steps ----------------
    V = []
    cols = [('messages consumed', 470), ('a recorded result', 620), ('messages sent', 770), ('new state', 920)]
    V += [lbl(16, 30, 'STEP', 'start', 't-cap'), lbl(86, 30, 'WHAT HAPPENED', 'start', 't-cap')]
    for name, x in cols:
        V.append(lbl(x + 65, 30, name.upper(), 'middle', 't-cap'))
    rows = [
      ('1', 'the model is called and asks for a tool', {0: "the user's message", 1: "the model's answer"}),
      ('2', 'the tool runs', {1: "the tool's result"}),
      ('3', 'the model is called again and writes the reply', {1: "the model's answer"}),
      ('4', 'the turn ends', {2: 'the reply', 3: 'state, status'}),
    ]
    for r, (n, what, fill) in enumerate(rows):
        y = 46 + r * 44
        row = [lbl(16, y + 23, n, 'start', 't-b'), lbl(86, y + 23, what, 'start')]
        for c, (name, x) in enumerate(cols):
            V += [f'<rect class="s-cell" x="{x}" y="{y}" width="130" height="36" rx="2"/>']
            if c in fill:
                row += [f'<rect class="s-commit" x="{x}" y="{y}" width="130" height="36" rx="2"/>', lbl(x + 65, y + 23, fill[c], 'middle', 't-s')]
        V.append(G(r + 1, *row))
    V += [lbl(16, 244, 'Four writes. Each one saves only the slots that step has something for.', 'start', 't-s t-m')]
    figV = svg(1080, 256, "One turn of an agent as four steps, with the slots each step fills. Step 1, the model is called and asks for a tool: consumes the user's message and records the model's answer. Step 2, the tool runs: records the tool's result. Step 3, the model is called again and writes the reply: records the model's answer. Step 4, the turn ends: sends the reply and saves the new state.", V)
    write_box = h['step_fig'].replace('One write to the store: all four, or none', 'One write per step: every slot the step fills, or none')
    write_box = write_box.replace('<figcaption>What a step commits. ', '<figcaption>The four slots of a step. ')
    STEP_CELLS = """<ul class="cells">
    <li><b class="h">If the node dies between steps</b><span>The turn is unfinished, so another node claims the actor even though no new message is waiting. That node reads the steps already saved and carries on from the last one.</span></li>
    <li><b class="h">How an agent carries on</b><span>The loop reads back the model answers and tool results already recorded and makes the next call. No finished call is made twice.</span></li>
    <li><b class="h">How a plain actor carries on</b><span>The handler runs again from the top over the same messages. Each recorded call hands back the saved answer instead of running, so the code arrives where the crash happened with the same values.</span></li>
    <li class="warn"><span class="tag">A limit to know</span><b class="h">A tool that was running at the crash</b><span>Arbor cannot know whether that tool finished. A tool marked read-only or safe to repeat runs again, under the same call id. A tool marked destructive stops the actor until a person decides. Any other tool is not run again, and the agent is told the outcome is unknown.</span><span>Making a repeat harmless is the job of the tool and the system behind the tool. Arbor hands every tool its call id as an idempotency key for that purpose, and Arbor's own modules already ignore a repeated call id.</span></li>
    <li><b class="h">A message that arrives mid-turn</b><span>By default the message joins the running turn at the next step boundary, and that step consumes the message.</span></li>
  </ul>"""
    out['step'] = S('step', 'What a step saves',
      P('Handling a message is not one write. When messages wake an actor, the work that follows is a <b>turn</b>, and a turn is a series of <b>steps</b>. A step is the smallest piece of work that is saved: one model call, one tool call, one call to another system, or the end of the turn. An agent that answers a question using one tool takes four steps.',
        'Each step ends in a single write to the store. The write has four slots, and a step fills the slots that step has something for. Whatever a step does fill is saved together or not at all. The other properties on this page follow from that write.'),
      write_box,
      FP('steps', figV, 'The message is consumed by the first step, not the last. From then on the message will never be delivered again, and the turn is marked unfinished until the final step is saved.', ['One turn of an agent that uses one tool.', 'Step 1. The model is called and asks for a tool. The user\'s message is consumed and the model\'s answer is recorded.', 'Step 2. The tool runs, and the result is recorded.', 'Step 3. The model is called again and writes the reply. That answer is recorded.', 'Step 4. The turn ends. The reply is sent and the new state is saved.', 'Four steps, four writes. Each write saved only the slots that step filled.'], 1900),
      STEP_CELLS)

    # ---------------- the trace of one turn (four steps) ----------------
    W = []
    W += [lbl(16, 24, 'SPAN', 'start', 't-cap'), lbl(260, 24, 'TIME', 'start', 't-cap'), lbl(984, 24, 'ADDED TO THE METER', 'end', 't-cap')]
    for x in (450, 600, 770, 800):
        W.append(f'<line class="ln-muted" x1="{x}" y1="34" x2="{x}" y2="290"/>')
    W += [lbl(16, 52, 'arbor.turn', 'start', 't-b'), '<rect class="s-box" x="260" y="38" width="540" height="20" rx="2"/>']
    spans = [(72, 'arbor.turn.step 1', 260, 190, 'arbor.llm.generate', 268, 172, '+ $0.0006', None),
             (136, 'arbor.turn.step 2', 456, 144, 'arbor.tool.call', 464, 126, '+ $0.0000', 'billing.lookup'),
             (200, 'arbor.turn.step 3', 606, 164, 'arbor.llm.generate', 614, 146, '+ $0.0007', None)]
    for y, name, x, w, child, cx, cw, cost, note in spans:
        W += [lbl(30, y + 14, name, 'start', ''), f'<rect class="s-commit" x="{x}" y="{y}" width="{w}" height="20" rx="2"/>']
        W += [lbl(44, y + 44, child, 'start', 't-m'), f'<rect class="s-soft" x="{cx}" y="{y + 30}" width="{cw}" height="20" rx="2"/>', lbl(984, y + 44, cost, 'end', '')]
        if note:
            W.append(lbl(cx + cw + 10, y + 44, note, 'start', 't-s t-m'))
    W += [lbl(30, 278, 'arbor.turn.step 4', 'start', ''), '<rect class="s-commit" x="776" y="264" width="24" height="20" rx="2"/>', lbl(812, 278, 'sends the reply', 'start', 't-s t-m')]
    W += ['<line class="ln" x1="880" y1="296" x2="984" y2="296"/>', lbl(984, 314, 'turn: $0.0013', 'end', 't-b')]
    W += [lbl(16, 342, 'session spend, against its cap', 'start', ''), '<rect class="s-box" x="260" y="332" width="540" height="10"/>', '<rect class="s-commit" x="260" y="332" width="5" height="10"/>', lbl(984, 342, '$0.0013 of $0.50', 'end', '')]
    figW = svg(1000, 356, "One turn as a trace. The turn span contains four step spans. Step 1 is a model call that adds 0.0006 dollars to the meter, step 2 a tool call, step 3 a model call that adds 0.0007 dollars, and step 4 sends the reply. Each step ends in a commit, shown as a dotted line. The turn cost 0.0013 dollars against a session cap of 50 cents.", W)
    out['trace_fig'] = F(figW, 'One turn of an agent: a model call that asks for a tool, the tool, the model call that writes the reply, and the final step that sends the reply. Each dotted line is a commit. The figures are examples. In a live run on 5 November 2026, five turns of the sample app on a small open-weights model cost $0.0024 in total.')

    # ---------------- streaming ----------------
    Gs = []
    Gs += [box(16, 120, 120, 52, 'the model'), box(200, 120, 190, 52, 'a node', 'running one step')]
    Gs += [box(470, 44, 280, 52, 'the live channel', 'Redis, or memory on one node', 's-flight'), box(470, 216, 280, 52, 'the store', "the step's one write", 's-commit')]
    Gs += ['<rect class="s-box" x="880" y="44" width="184" height="224" rx="2"/>', lbl(972, 160, 'a browser', 'middle', 't-h')]
    Gs += [G(1, arr(136, 146, 198, 146), lbl(167, 138, 'tokens'))]
    Gs += [G(2, arr(390, 134, 468, 76, 'ln-flight', 'ah-flight'), lbl(384, 112, 'each piece, as it arrives', 'end'), lbl(610, 116, 'not saved, never replayed', 'middle', 't-s c-flight'))]
    Gs += [G(3, arr(750, 70, 878, 70, 'ln-flight', 'ah-flight'), lbl(814, 62, 'delta'), lbl(972, 76, 'shows each piece', 'middle', 't-s t-m'))]
    Gs += [G(4, arr(390, 160, 468, 238, 'ln-commit', 'ah-commit'), lbl(384, 194, 'one write, when the step ends', 'end'), lbl(610, 204, 'saved, numbered, replayable', 'middle', 't-s c-commit'))]
    Gs += [G(5, arr(750, 242, 878, 242, 'ln-commit', 'ah-commit'), lbl(814, 234, 'entry 28'), lbl(972, 248, 'keeps the saved reply', 'middle', 't-s t-m'))]
    Gs += [lbl(16, 304, 'If the step is never saved, the pieces already shown are withdrawn and the next attempt streams again.', 'start', 't-s t-m')]
    figG = svg(1080, 316, "Streaming in Arbor. Tokens flow from the model to a node running one step. The node sends each piece of text over a live channel to the browser as a delta, which is not saved. When the step ends, one write to the store saves the whole reply, which reaches the browser as a numbered entry. The browser shows each piece and keeps the saved reply.", Gs)
    out['streaming'] = S('streaming', 'How streaming works',
      P('Streaming looks like a problem for a system that saves work in steps. If nothing counts until the step is saved, how does the user see words appear? Arbor sends the same reply down two channels.',
        'While the model is writing, the node pushes each piece of text to a live channel. That channel is fast and nothing in that channel is saved. When the step ends, the whole reply is saved in the same write as the rest of the step, and reaches the client as a numbered entry.'),
      FP('streaming', figG, 'The live channel is for the eyes. The saved entry is the record. A client shows pieces as they arrive and replaces them with the saved reply, which can differ from the streamed text only in whitespace.', ['One reply, two channels.', 'The model starts writing.', 'The node pushes each piece of text to the live channel. Nothing is saved yet.', 'The browser shows the words as they arrive.', 'The step ends. One write saves the whole reply.', 'The saved entry reaches the browser and takes the place of the pieces.', 'One channel for speed, one for the record.'], 1700),
      '''<ul class="cells">
    <li><b class="h">One stream for the client</b><span>The client library returns both channels as one stream of frames: <code>delta</code> for a piece of text, <code>message</code> for a saved entry with a position, and <code>tool_progress</code> for a running tool. <a href="#integrate">See a client</a>.</span></li>
    <li><b class="h">Reconnecting</b><span>A browser that reloads asks for every entry after the last position the browser saw, and gets the conversation back. Pieces are never replayed, only saved entries.</span></li>
    <li><b class="h">When a step fails mid-sentence</b><span>The step was never saved, so the reply does not exist. The client receives a retraction for the text already shown, and the next attempt streams from the start.</span></li>
    <li><b class="h">Several actors at once</b><span>Each actor that speaks to the user has a live channel of its own, so an assistant and a subagent can both stream while they work.</span></li>
  </ul>''')

    # ---------------- connecting your app ----------------
    I = []
    I += [box(16, 38, 172, 52, 'a browser', 'the client library'), box(16, 138, 172, 52, 'your backend', 'your own login, your data'), box(16, 238, 172, 52, 'your webhook', 'SMS, email, a queue')]
    I += ['<rect class="s-box" x="560" y="24" width="200" height="280" rx="2"/>', lbl(660, 156, 'an Arbor node', 'middle', 't-h'), lbl(660, 176, 'the /v1 API', 'middle', 't-s t-m')]
    I += [arr(188, 54, 558, 54), lbl(373, 46, 'send a message, answer a call'), arr(558, 76, 190, 76), lbl(373, 94, 'one stream: saved entries and live text')]
    I += [arr(188, 154, 558, 154), lbl(373, 146, "post to a customer's partition"), arr(558, 176, 190, 176), lbl(373, 194, 'the session reached, or opened')]
    I += [arr(558, 264, 190, 264, 'ln-commit', 'ah-commit'), lbl(373, 256, 'one signed POST per saved entry', 'middle', 't-s c-commit')]
    I += [box(840, 38, 224, 52, 'an exposed root', 'the actor the outside reaches'), box(840, 138, 224, 52, 'the outbox', 'numbered, saved entries', 's-commit'), box(840, 238, 224, 52, 'the live channel', 'text in progress, not saved', 's-flight')]
    I += [arr(760, 64, 838, 64), arr(838, 164, 762, 164, 'ln-commit', 'ah-commit'), arr(838, 264, 762, 264, 'ln-flight', 'ah-flight')]
    figI = svg(1080, 326, "Three kinds of caller and an Arbor node. A browser using the client library sends messages and answers calls, and receives one stream of saved entries and live text. Your backend posts to a customer's partition and learns which session was reached or opened. Your webhook receives one signed POST per saved outbox entry. Inside the node, an exposed root is the actor the outside reaches, the outbox holds numbered saved entries, and the live channel carries text in progress.", I)
    CLIENT = open(h['client_src']).read()
    out['integrate'] = S('integrate', 'Connecting your app to Arbor',
      P('Arbor is a server with an HTTP API, and your product sits in front of that API. There are three ways to connect, and most products use more than one.',
        '<b>A browser or a mobile app</b> uses the client library. The library opens a session at a root the app exposes, sends messages, and follows one stream of everything the session sends out. That stream carries the saved entries, the live text while a reply is being written, and any call that is waiting for this person.',
        '<b>Your own backend</b> signs people in with your own login and decides who each caller is. A backend can also post to a <b>partition</b> by key, such as a customer id, without knowing any session id. Arbor delivers the message to that customer\'s open session, or opens one.',
        '<b>A webhook</b> is for channels with no browser listening, such as SMS or email. An ingress can push each saved outbox entry of an exposed root to your endpoint as one signed request, at least once, with a key your endpoint can use to ignore a repeat.'),
      F(figI, 'A participant reads the outbox and never an actor\'s private ledger. Each entry is addressed, so the stream a person receives holds only what that person may see.'),
      '''<div class="two">
    <div class="prose">
      <p>This is a complete client. The script opens a session, asks a question, and prints what arrives. The <code>delta</code> frames are the words as the model writes them. The <code>message</code> frame is the saved reply, with a position.</p>
      <p>A client that reconnects passes the last position seen, and receives every saved entry after that position. A page reload rebuilds the whole conversation the same way.</p>
      <p>The node also builds a typed client for each app, from the app's own declaration, and serves that package from a registry built into the node. The app's roots, roles, client tools and events arrive as types.</p>
    </div>
''' + pre(CLIENT, 'ts') + '''
  </div>''',
      '''<pre class="code out"><b>$ node chat.mjs</b>
fact participant_joined
posted user_msg
streamed: "Middlemarch was written by George Eliot."
saved at position 260: "Middlemarch was written by George Eliot."</pre>
<p class="note">Real output from that script against the released binary, 5 November 2026.</p>''',
      '''<ul class="cells">
    <li><b class="h">Answering a waiting call</b><span>An approval, or a tool that runs in the browser such as a dice roll, arrives in the stream as a waiting call. The client answers, and the agent carries on.</span></li>
    <li><b class="h">More than one person</b><span>Each person connects with a token of their own and joins in a role. Each stream is filtered for its reader, so a private message reaches one browser only.</span></li>
    <li><b class="h">Events from the client</b><span>An app can declare its own events, such as a button press or a status change, which arrive in an actor's inbox like any other message.</span></li>
    <li><b class="h">Files</b><span>A client can store a file in the session and refer to that file in a message. Arbor refuses a reference the sender may not read.</span></li>
  </ul>''')

    # ---------------- the run tool ----------------
    RUNPROG = open(h['run_prog']).read()
    out['run'] = S('run', 'Letting the model write a program',
      P('An agent normally calls one tool at a time. Each call is a model response, and every result goes back into the model\'s context whether the model needs all of that result or not. Ten lookups cost ten round trips.',
        'With the <code>run</code> tool, the model writes a short JavaScript program instead. The program calls the tools, loops, filters, and returns only what the answer needs. In Arbor every call the program makes is still a saved step. If the node dies halfway through, the program starts again from the top, and each call already made hands back the saved result without running again.'),
      '''<div class="two">
    <div class="prose">
      <p>This is a program a model wrote, unedited. The sample app is a bookshop's order desk with three tools. The question was who the three biggest spenders were last month. The orders come ten to a page, so the answer needs four pages and three customer lookups.</p>
      <p>The model defined a function and never called it. Models often write code that way, so the tool runs <code>main</code> when a program does nothing but define functions, and uses the value of a final expression when there is no <code>return</code>.</p>
      <p>The model read back one small result: three names and three totals. None of the 34 orders entered the model's context.</p>
    </div>
''' + pre(RUNPROG, 'ts') + '''
  </div>''',
      SHOT('run-activity', 2100, 1458, "The Activity tab for the analyst agent's session. The agent calls run with a program, then seven rows follow, each a program call with its own checkpoint step: orders_page for pages 1 to 4 and customer_get for three customers, each ending in ok. The turn took 11 steps and cost 0.0007 dollars, and the reply names the three biggest spenders.", "That program running. Each row marked <code>program</code> is one tool call the program made, and each is a checkpoint step of its own. The whole turn cost $0.0007."),
      '''<figure>
<div class="plate mxwrap">
<table class="mx plain wide"><thead><tr><th scope="col">Same question, same model, same three tools</th><th scope="col">One tool call at a time</th><th scope="col" class="us">With a program</th></tr></thead><tbody>
<tr><th scope="row">Model responses</th><td>3</td><td class="us">2</td></tr>
<tr><th scope="row">Tool calls</th><td>2</td><td class="us">1 program, with 7 calls inside</td></tr>
<tr><th scope="row">Tokens the model wrote</th><td>4,329</td><td class="us">1,705</td></tr>
<tr><th scope="row">Cost</th><td>$0.0016</td><td class="us">$0.0007</td></tr>
<tr><th scope="row">The answer</th><td>Wrong. The agent stopped after two of the four pages.</td><td class="us">Right. All four pages were read.</td></tr>
</tbody></table>
</div>
<figcaption>One run of each on 5 November 2026, with a small open-weights model. The agent without the program gave up paging early, which a larger model might not do. This shows the shape of the saving and is not a benchmark.</figcaption>
</figure>''',
      '''<ul class="cells">
    <li><b class="h">Every call inside is a step</b><span>A test kills the node between a program's second and third call. On resume the first two calls are not made again, and the result is the same.</span></li>
    <li><b class="h">The same rules apply inside</b><span>Approvals, guardrail rules, spending caps and a fork's recorded answers hold for a call a program makes exactly as for any other tool call.</span></li>
    <li><b class="h">A small surface</b><span>A program sees the agent's tools and nothing else: no network, no files, no messages, no other agents. The clock and random numbers are recorded, so a rerun takes the same path.</span></li>
    <li><b class="h">Declared by the app</b><span>An agent has <code>run</code> only when the app says so, with a limit on calls and time. The defaults are 50 calls and 60 seconds.</span></li>
  </ul>''')

    # ---------------- plain actors ----------------
    ROUTER = open(h['router_src']).read()
    out['actors'] = S('actors', 'Plain actors: ordinary code with saved state',
      P('An agent is the wrong tool for a decision that should always come out the same way. Routing, state machines, timers and status changes belong in ordinary code. In Arbor that code is a plain <b>actor</b>: the same durable unit as an agent, with no model inside.',
        'This example assigns each conversation to a cohort once, with a slow call to another system, and then sends every message to the agent for that cohort. The whole app is below. The code is seed 17 in the repository, and tests run that seed on every build.'),
      pre(ROUTER, 'ts'),
      '''<ul class="cells">
    <li><b class="h">The outside call is a checkpoint</b><span>Arbor records the answer from the experiments service the moment the answer arrives. A crash after that line does not call the service again.</span></li>
    <li><b class="h">State is saved with the step</b><span><code>ctx.state.cohort</code> is written in the same step that set the value. The second message finds the cohort already there, on whichever node handles that message.</span></li>
    <li><b class="h">A timer is a message</b><span>The actor sends itself a <code>check_in</code> for ten minutes later. Arbor keeps the message and wakes the actor when the time comes, with no process waiting.</span></li>
    <li><b class="h">A label for everyone else</b><span>The cohort is also set as a session label, so sessions can be listed, filtered and costed by cohort.</span></li>
  </ul>''',
      SHOT('router-activity', 2100, 1312, "The Activity tab for a session of the routing example, with steps shown. In the router's second turn, a checkpoint step records an HTTP GET to the experiments service returning 200, and a check-in message to the router itself is queued. The careful agent then replies. In the router's third turn there is one step and no HTTP call. The session header shows the label cohort equals b.", "That app, sent two messages. The first message makes the router call the experiments service, which is saved as a checkpoint, and queue the check-in. The second message takes one step and makes no call. The header shows the <code>cohort=b</code> label. The service was called once for the two messages."))

    # ---------------- between messages, and where a turn runs ----------------
    T = []
    for x in (180, 346, 825):
        T.append(f'<line class="ln-muted" x1="{x}" y1="36" x2="{x}" y2="282"/>')
    T += [lbl(180, 28, 'Mon 09:14', 'middle', 't-s t-m'), lbl(346, 28, 'Mon 09:31', 'middle', 't-s t-m'), lbl(825, 28, 'Wed 16:02', 'middle', 't-s t-m'), lbl(700, 28, 'a restart', 'middle', 't-s t-b c-lost')]
    T += [lbl(16, 82, 'a process per', 'start', 't-b'), lbl(16, 98, 'conversation', 'start', 't-b')]
    T += ['<rect class="s-flight" x="160" y="70" width="540" height="30"/>', lbl(430, 89, 'held in memory by one machine'), '<rect class="s-lost" x="700" y="70" width="240" height="30"/>', lbl(820, 89, 'gone', 'middle', 't-s c-lost')]
    T += [lbl(16, 162, 'a stateless', 'start', 't-b'), lbl(16, 178, 'web service', 'start', 't-b')]
    for x1, x2 in ((200, 330), (362, 800), (850, 940)):
        T.append(f'<line class="ln-muted" x1="{x1}" y1="165" x2="{x2}" y2="165"/>')
        T.append(f'<line class="ln-muted" x1="{x1}" y1="245" x2="{x2}" y2="245"/>')
    for x, w in ((160, 40), (330, 32), (800, 50)):
        T.append(f'<rect class="s-box" x="{x}" y="150" width="{w}" height="30" rx="2"/>')
        T.append(f'<rect class="s-commit" x="{x}" y="230" width="{w}" height="30" rx="2"/>')
    T += [lbl(560, 156, 'history in a database, nothing running', 'middle', 't-s t-m'), lbl(560, 236, 'rows in the store, nothing running', 'middle', 't-s t-m')]
    T += [lbl(16, 249, 'Arbor', 'start', 't-b')]
    T += [lbl(180, 278, 'node A'), lbl(346, 278, 'node C'), lbl(825, 278, 'node B'), lbl(700, 298, 'nothing to lose in the lower two', 'middle', 't-s t-m')]
    T += ['<line class="ln-lost" x1="700" y1="36" x2="700" y2="282"/>']
    figT = svg(1000, 306, "Three timelines of one conversation over three days. A process per conversation is held in memory by one machine and is gone after a restart. A stateless web service runs three short requests and keeps the history in a database between them. Arbor runs three short turns on different nodes with only rows in the store between them. A restart between messages loses nothing in the second and third.", T)

    U = []
    U += [lbl(16, 24, 'A STATELESS WEB SERVICE', 'start', 't-cap'), lbl(576, 24, 'ARBOR', 'start', 't-cap'), '<line class="ln-muted" x1="540" y1="16" x2="540" y2="306"/>']
    U += [lbl(16, 66, 'the caller', 'start', 't-b'), '<rect class="s-box" x="110" y="50" width="390" height="22" rx="2"/>', lbl(305, 65, 'one request, open for the whole turn')]
    U += [lbl(16, 122, 'one server', 'start', 't-b')]
    for x, w, t, c in ((110, 58, 'load', 's-flight'), (172, 70, 'model', 's-flight'), (246, 52, 'tool', 's-flight'), (302, 84, 'subagent', 's-flight'), (390, 66, 'model', 's-flight'), (460, 40, 'save', 's-commit')):
        U += [f'<rect class="{c}" x="{x}" y="100" width="{w}" height="34" rx="2"/>', lbl(x + w / 2, 121, t)]
    U += ['<line class="ln-lost" x1="344" y1="92" x2="344" y2="152"/>', lbl(344, 168, 'a crash here loses the whole turn', 'middle', 't-s c-lost')]
    U += [lbl(16, 214, 'Nothing is saved until the last block.', 'start', 't-s t-m'), lbl(16, 232, 'A subagent runs inside the same request.', 'start', 't-s t-m'), lbl(16, 250, 'With no request there is no work: no timers,', 'start', 't-s t-m'), lbl(16, 266, 'and nothing carries on in the background.', 'start', 't-s t-m')]
    U += [lbl(576, 66, 'the caller', 'start', 't-b'), '<rect class="s-commit" x="670" y="50" width="60" height="22" rx="2"/>', lbl(700, 65, 'post'), '<line class="ln-muted" x1="734" y1="61" x2="1056" y2="61"/>', lbl(895, 54, 'returns at once, then follows the stream', 'middle', 't-s t-m')]
    U += [lbl(576, 122, 'node A', 'start', 't-b'), lbl(670, 94, 'the assistant', 'start', 't-s t-m')]
    for x, w in ((670, 60), (734, 66), (962, 62)):
        U += [f'<rect class="s-commit" x="{x}" y="100" width="{w}" height="34" rx="2"/>', lbl(x + w / 2, 121, 'step')]
    U += [lbl(576, 178, 'node B', 'start', 't-b')]
    for x, w in ((744, 50), (798, 52), (854, 48), (906, 46)):
        U += [f'<rect class="s-commit" x="{x}" y="156" width="{w}" height="34" rx="2"/>', lbl(x + w / 2, 177, 'step')]
    U += [lbl(1056, 150, 'a subagent', 'end', 't-s t-m'), arr(770, 134, 770, 154), arr(930, 156, 976, 136)]
    U += [lbl(576, 234, 'node C', 'start', 't-b')]
    for x, w in ((700, 66), (770, 70)):
        U += [f'<rect class="s-commit" x="{x}" y="212" width="{w}" height="34" rx="2"/>', lbl(x + w / 2, 233, 'step')]
    U += [lbl(848, 233, 'the copilot, another root', 'start', 't-s t-m')]
    U += [lbl(576, 274, 'Each block is a step, saved when the step ends.', 'start', 't-s t-m'), lbl(576, 292, 'A crash loses one block, and another node carries on.', 'start', 't-s t-m')]
    figU = svg(1080, 312, "Where one turn runs. In a stateless web service the caller holds one request open while one server loads the history, calls the model, runs a tool, runs a subagent, calls the model again and saves at the end; a crash before the save loses the whole turn. In Arbor the caller's post returns at once and the caller follows a stream; the assistant runs on node A, a subagent on node B and the copilot on node C at the same time, and every step is saved when the step ends.", U)

    out['idle'] = S('idle', 'What runs between messages, and where a turn runs',
      P('There are two common ways to host an agent. The first keeps a process in memory for as long as the conversation lives, which ties the conversation to one machine. The second, and the more common, is a stateless web service: a request arrives, the service loads the agent\'s configuration and the conversation history, runs the turn, saves, and answers.',
        'Between messages, the stateless service and Arbor look alike. Nothing is running, and a restart loses nothing.'),
      F(figT, 'One conversation of three messages over three days, hosted three ways. Time is not to scale.'),
      P('The difference is inside a turn. In a stateless service, one request on one machine does all the work, and saves once at the end. A crash, a deploy or a timeout in the middle loses the model calls already paid for, and a retry may repeat a tool that already ran. A subagent is a function called inside that request. When the response has gone, nothing can happen until the next request.',
        'In Arbor a turn does not belong to a request. Posting a message returns at once. Each actor is picked up separately by whichever node is free, so an assistant, a subagent and a second root can run on three machines at the same moment. Each step is saved as soon as the step ends. Work carries on after the caller disconnects, and a timer can wake an actor with no caller at all.'),
      F(figU, 'The same turn, hosted two ways. A lease stops two nodes from running the same actor, and each actor\'s steps stay in order.'))

    # ---------------- postgres ----------------
    Q = []
    for i, y in enumerate((44, 122, 200)):
        Q += [box(16, y, 150, 50, f'node {"ABC"[i]}', 'holds nothing')]
    Q += ['<rect class="s-box" x="420" y="30" width="330" height="236" rx="2"/>', lbl(585, 54, 'Postgres', 'middle', 't-h')]
    for i, (t, sub) in enumerate((('inbox', 'messages waiting, with a due time'), ('actors', 'state, lease holder, epoch'), ('ledger', 'every saved step, in order'), ('meter', 'exact totals per actor and session'))):
        y = 70 + i * 46
        Q += [f'<rect class="s-commit" x="436" y="{y}" width="298" height="38" rx="2"/>', lbl(450, y + 16, t, 'start', 't-b'), lbl(450, y + 31, sub, 'start', 't-s t-m')]
    Q += [arr(166, 76, 418, 100), lbl(292, 66, 'claim: a lease, skipping taken rows')]
    Q += [arr(166, 147, 418, 147, 'ln-commit', 'ah-commit'), lbl(292, 139, 'commit a step: one transaction', 'middle', 't-s c-commit')]
    Q += [arr(418, 218, 168, 226), lbl(292, 244, 'notify: work is ready')]
    Q += [box(830, 70, 234, 50, 'Redis', 'live text, not the record', 's-flight'), box(830, 150, 234, 50, 'blob store', 'files and archives')]
    Q += [arr(750, 95, 828, 95), arr(750, 175, 828, 175)]
    Q += [lbl(16, 292, 'A commit from a node whose lease was taken over carries an old epoch, and Postgres refuses the write.', 'start', 't-s t-m')]
    figQ = svg(1080, 304, "Three nodes that hold nothing all talk to one Postgres database, which holds the inbox, the actors with their lease holder and epoch, the ledger of saved steps and the meter. A node claims an actor by taking a lease and skipping rows held by others, commits each step in one transaction, and is notified when work is ready. Redis carries live text and streams and is not the record. A blob store holds files and archives.", Q)
    out['postgres'] = S('postgres', 'How Postgres provides the durability, and what that means for scale',
      P('Arbor has no storage engine of its own. In a fleet, every durable fact lives in Postgres, one database unless a deployment places tenants apart (<a href="#placement">the next section</a>), and three ordinary Postgres features do the work.',
        '<b>One transaction per step.</b> A step is saved by one stored procedure. That procedure marks the messages consumed, stores the recorded result, inserts the messages sent, writes the new state and adds to the meter, all in one transaction. The procedure takes the session\'s row first, so the commits of one session happen one after another and the record of a session has a single order.',
        '<b>Row locks for claims.</b> A node finds actors with work due and takes a lease on each, skipping any row another node is already taking. A lease expires if the node stops renewing. Each new lease raises the actor\'s epoch, and a commit that carries an old epoch is refused.',
        '<b>Notifications for waking.</b> A commit that leaves work for another actor sends a notification in the same transaction, so nodes hear about new work only when that work really exists. Nodes also poll, in case a notification is lost.'),
      F(figQ, 'Nodes can be added and removed freely because they hold nothing. Redis is used for speed and can be lost without losing a conversation.'),
      P('<b>The scale of one database is the scale measured so far.</b> Here is what has been measured, and what has not.'),
      '''<figure>
<div class="plate mxwrap">
<table class="mx plain"><thead><tr><th scope="col">Commit test</th><th scope="col">Commits per second</th><th scope="col">Median commit</th><th scope="col">Slowest 1%</th></tr></thead><tbody>
<tr><th scope="row">1 session, 1 actor</th><td>1,196</td><td>0.60 ms</td><td>0.78 ms</td></tr>
<tr><th scope="row">1 session, 4 actors</th><td>1,437</td><td>2.36 ms</td><td>5.01 ms</td></tr>
<tr><th scope="row">1 session, 16 actors</th><td>1,324</td><td>11.56 ms</td><td>18.55 ms</td></tr>
<tr><th scope="row">16 sessions, 1 actor each</th><td>10,414</td><td>1.18 ms</td><td>1.58 ms</td></tr>
</tbody></table>
</div>
<figcaption>The commit procedure alone, measured on 5 October 2026 against Postgres 17.5 on the same laptop, an Apple M5 Pro. Each step wrote about 2 kB, one outbox entry and one message. This is not a load test of a whole node.</figcaption>
</figure>''',
      '''<ul class="cells">
    <li><b class="h">Conversations waiting on a person</b><span>They cost storage and nothing else. The number that can be open at once is a question of disk, not throughput.</span></li>
    <li><b class="h">Conversations with a turn in flight</b><span>An actor commits one step every few seconds, because each step waits on a model or a tool. In the game above, a turn of four steps took about nine seconds. Ten thousand commits a second is therefore far more than ten thousand busy conversations. Some other limit arrives first: the next two cells say which.</span></li>
    <li><b class="h">One very busy session</b><span>All the actors of one session share about 1,300 to 1,500 commits a second, because their commits queue on the session's row. That queue is what keeps the session's spend exact.</span></li>
    <li><b class="h">The ceiling today</b><span>A load test of whole nodes on the same laptop, with a scripted model and miniredis standing in for Redis, first peaked at about 740 turns and 1,500 commits a second on Postgres with 50 sessions at once, then fell to about 175 turns a second at 200 sessions, and to 7 on SQLite, while each commit stayed at a few milliseconds. The limit it found was not the commit but the read of an actor's own ledger, whose query cost more with every row in the database. With that read fixed, SQLite serves about 300 turns a second at 200 sessions instead of 7, its slowest commits down from about half a second to 16 ms. Postgres did not move, about 730 turns a second at 50 sessions and 180 at 200, because what limits it at 200 is now the test's stand-in for Redis, not Arbor: the database and the node sit mostly idle while the stand-in's lock is contended. Beyond it, every commit of a deployment goes to its Postgres primary. Nodes scale out; a primary does not. What lets a deployment grow past one primary is placement, below: every row already knows its tenant, and a store that routes by tenant to several databases is an implementation of the store, not a change to Arbor. That store exists over in-memory databases, as the proof; the one over several Postgres databases is not built.</span></li>
    <li><b class="h">Not measured yet</b><span>A managed Postgres with synchronous replicas, where each commit is slower; real Redis under many followers, which is what the Postgres numbers at 200 sessions wait on; and more than two nodes.</span></li>
  </ul>''')

    # ---------------- placement ----------------
    R = []
    R += [lbl(16, 33, 'AN OPEN', 'start', 't-cap'), box(16, 46, 170, 62, 'app care', 'partition acme', 's-soft')]
    R += [arr(188, 77, 284, 77), lbl(236, 66, 'app, partition', 'middle', 't-s t-m')]
    R += [box(286, 46, 170, 62, 'the placer', 'by app: "care"', 's-commit')]
    R += [arr(458, 77, 554, 77), lbl(506, 66, 'placement', 'middle', 't-s t-m')]
    R += [f'<rect class="s-ghost" x="556" y="18" width="254" height="196" rx="2"/>']
    R += [box(568, 32, 230, 40, 'session care.3f2a9c1e', None, 's-box'), box(568, 80, 230, 40, 'actor care.9b1c2a6f', None, 's-box'), box(568, 128, 230, 40, 'binding care.2a6f0d5e', None, 's-box')]
    R += [lbl(568, 200, 'EVERY ID THE KERNEL MINTS', 'start', 't-cap')]
    R += [arr(812, 100, 866, 100), lbl(839, 89, 'request', 'middle', 't-s t-m')]
    R += [box(868, 70, 196, 62, 'the routed store', 'reads the prefix, forwards', 's-flight')]
    R += [arr(966, 134, 966, 176)]
    R += [box(880, 178, 172, 48, 'Postgres: local', 'the only handle today', 's-box')]
    R += [lbl(16, 250, 'Today: one handle, the local database. The table from placement to database and the store over several Postgres databases are not built;', 'start', 't-s t-m')]
    R += [lbl(16, 266, 'the same store over two in-memory databases passes the whole contract suite, which is what keeps the abstraction honest.', 'start', 't-s t-m')]
    figR = svg(1080, 276, "An open names an app and a partition. The placer, a pure function of those two, answers a placement, by app by default, here care. Every id the kernel mints for the session, the session's own, its actors' and its bindings', carries that placement as a prefix, and every row derives it from the id it holds. A request that names any of those ids is read by the routed store, which forwards it to the database holding that placement. Today there is one handle, the local database.", R)
    out['placement'] = S('placement', 'Where a tenant lives: the placer',
      P('A tenant in Arbor is a partition: the key an app declares for a session, a customer account, a campaign, a store, chosen when the session opens. Everything that must stay together stays inside it. Only three operations ever cross sessions, and each stays inside one partition: admission under <code>one</code> and <code>once</code>, the handover to a successor session, and memory scoped to the partition.',
        'So the partition is also the unit of placement. When a session opens, a function called the placer takes the app and the partition and answers a placement: the name of the tenant the session belongs to. The default placer answers the app\'s name, so every app is a tenant from the first day. A deployment chooses its placer once, at boot, and it never runs again for that session.',
        'The answer is written into every id the kernel mints for the session: the session\'s own, its actors\' and its bindings\' are all <code>&lt;placement&gt;.&lt;uuid&gt;</code>. Every row in the database names one of those ids, so every row derives its placement from an id it already holds, and no row is written differently for it. A request that names a session, an actor or a binding carries its placement with it, and a store that routes by placement forwards it with no lookup. The placement is a name, not a location, so moving a tenant to another database changes a table and leaves every id valid.'),
      F(figR, 'The placer runs once per session. After that the ids carry the answer, and the store reads it back.'),
      P('<b>What is built and what is not.</b> The placer, the placed ids and the placement on every row are in Arbor. The store that routes by placement exists, and its job today is to keep the abstraction honest: it runs the whole contract suite over two in-memory databases, with sessions landing on both, and the runtime\'s fault tests on top. The same store over several Postgres databases, and the table that says which tenant lives on which, are not built; they wait for a deployment that needs them. Until then every deployment is one Postgres database, and that is what the numbers above measure.',
        'Two consequences are worth knowing. Reads that span tenants, the operator\'s listing of every session or stats across apps, become a query per database merged by the store; a tenant\'s own requests touch one. And a custom placer, say a tenant read from an attribute of the token through the partition, is a Go function handed to the node: a program of your own that imports Arbor as a library, calls <code>cli.NewRoot(arbor.WithPlacer(yours))</code> and builds the same binary, with no fork to keep up to date.'))

    # ---------------- agent first ----------------
    CLI = '''<pre class="code out"><b>$ arbor docs search "held call"</b>
docs/scripting.md:1629  Writing Arbor bundles > 3. API reference > Held calls: approval, client tools, external work
    A tool call's outcome is a status: a result, an error, or held, waiting on a person's approval ...

<b>$ arbor settings schema --app router-demo</b>
app.budget.session_micros   int       -    the default pool, in micro-dollars; 0 = none
app.budget.soft_pct         int       80   conserve mode from here, as a percentage of the pool
app.lifetime.idle           duration  -    terminate after this long without a turn; 0 = never
...

<b>$ arbor session open --app router-demo --root nope --json; echo "exit $?"</b>
{"code":"conflict.ingress_root","reason":"ingress \\"latest\\" of app \\"router-demo\\" yields no
 revision with root \\"nope\\"","details":[{"field":"ingress","code":"ingress", ...},{"field":"root","code":"not_defined", ...}],
 "retryable":false,"trace_id":"56907e777cdcca1e0414b355171a7930"}
exit 5</pre>
<p class="note">Real output from the released binary, shortened where marked with dots.</p>'''
    out['agents'] = S('agents', 'Built to be operated by a coding agent',
      P('An app on Arbor has many moving parts: actors, prompts, settings, releases, evals, monitors, experiments. No settings screen makes that simple, and Arbor does not try. The assumption is that a coding agent builds and manages the app from a terminal, with a person reviewing. A person can use the same commands by hand.',
        'So the command line is the main interface, and the command line was designed for a program to read.'),
      '''<ul class="cells">
    <li><b class="h">Everything answers in JSON</b><span>Every command takes <code>--json</code>. An error is one JSON object with a stable code, the fields at fault and whether a retry can help. The exit code follows the kind of error.</span></li>
    <li><b class="h">The documentation is in the binary</b><span><code>arbor docs search</code> and <code>arbor docs get</code> work offline, and match the version that is running. A new project gets an <code>AGENTS.md</code> that points the agent there.</span></li>
    <li><b class="h">Nothing pages, and a script is never asked</b><span>A command that destroys something runs only with <code>--yes</code>; without it a terminal is asked once, and a script is refused rather than left waiting for a keypress. A list that is too long returns a cursor for the next page.</span></li>
    <li><b class="h">Changes are staged, then published</b><span>An agent stages settings into a draft, a person or the agent reviews the draft, and one command publishes the draft as a new revision. A write with wider effect is a separate command, never a flag.</span></li>
  </ul>''',
      CLI,
      P('The console has a different job. The console shows what is there: sessions, the actor graph, timelines, costs, the configuration and its history. Every screenshot on this page is the console. The work of changing an app goes through the terminal.'))

    # ---------------- temporal ----------------
    rows = [
      ('What the project is', 'A general engine for durable workflows, with SDKs in several languages, proven at very large scale.', 'A runtime for conversations between several people and agents. Narrower, and much younger.'),
      ('How state is rebuilt after a crash', 'Workflow code is run again against the recorded history. The code must be deterministic, and changing the code of a running workflow can fail with a non-determinism error.', 'Each actor\'s state is saved data, and no code runs to rebuild that state. Only a turn that was cut short is run again, over the same messages, with each recorded result handed back. A session keeps the app version that the session started on.'),
      ('A very long conversation', 'One workflow\'s history is limited to 51,200 events or 50 MB. A long-lived workflow has to continue as a new one.', 'An actor\'s record is rows in a table. An agent that has summarized its past reads from where the summary ends.'),
      ('Streaming text to a user', 'Workflow Streams now exist and are marked experimental. They are built from signals and polling updates, with about 100 ms per round trip, and a retried model call publishes its events a second time.', 'A live channel beside the commit, with the saved entry as the record. See <a href="#streaming">how streaming works</a>.'),
      ('What an agent app still needs', 'Sessions for several people, roles, private delivery, shared memory, a model gateway, evals with monitors and experiments, and a console are yours to build on top.', 'Those are part of the runtime.'),
      ('Cost', 'Temporal Cloud charges for every action: $50 per million at list price, falling to $25 at the highest published tier, with a $500 monthly minimum on the Business plan. Starting an activity, a retry, a timer, a signal and an update each count. Self-hosting is free software and a cluster to run.', 'One binary and one Postgres database. No fee per step.'),
      ('Scale', 'Built to spread across many machines and databases.', 'One Postgres database by default; every row is placed by tenant, and a store over several databases is an implementation, not a rewrite. See <a href="#placement">where a tenant lives</a>.'),
    ]
    tb = '<table class="mx plain wide"><thead><tr><th scope="col"></th><th scope="col">Temporal</th><th scope="col" class="us">Arbor</th></tr></thead><tbody>' + ''.join(f'<tr><th scope="row">{a}</th><td>{b}</td><td class="us">{c}</td></tr>' for a, b, c in rows) + '</tbody></table>'
    out['temporal'] = S('temporal', 'Arbor and Temporal',
      P('Temporal is the best known system for durable execution, and the idea at the centre of Arbor, saving the result of each costly call so a restart never repeats that call, comes from that line of work. People reasonably ask why Arbor is not simply built on Temporal.'),
      '<figure>\n<div class="plate mxwrap">\n' + tb + '\n</div>\n<figcaption>Temporal\'s side is from Temporal\'s own documentation and pricing page, read on 5 November 2026.</figcaption>\n</figure>',
      P('<b>Why Arbor is not built on Temporal.</b> There are four reasons.',
        '<b>The step has to be one transaction with the session\'s own data.</b> Arbor\'s guarantees come from saving the messages consumed, the new state, the messages sent, who may read each one, and the exact spend in a single write. On Temporal the workflow history would be one store and the session\'s data another, with no transaction across the two.',
        '<b>Cost, when there are many steps.</b> In an agent app nearly everything is an action: each model call, each tool call, each message in, each timer. A service with a million conversations a month, twenty turns in each and five actions in a turn produces a hundred million actions. That is about $3,400 a month at Temporal Cloud\'s list prices, before storage. Streaming adds to the count, because Workflow Streams are built from signals and updates, and both are billed. Per turn, five actions cost about $0.00025. In the runs shown on this page, with a small open-weights model, a turn cost between $0.0001 and $0.0007 in model fees, so the fee for orchestration would have been about as large as the fee for the model. Arbor\'s cost for the same steps is the database. These figures are estimates from the public price list, not measurements.',
        '<b>Streaming.</b> For most of the time Arbor was being designed, Temporal offered no supported way to stream text out of a durable step, and the usual advice was to add a separate service for the stream. That has changed with Workflow Streams, which are still marked experimental.',
        '<b>Agent code changes every day.</b> Prompts, tools and routing are edited constantly. A model that replays code against history asks for care with every such change to anything still running. Arbor pins each session to a version, and the only code that is ever run again is a single interrupted turn.'),
      P('<b>When Temporal is the better choice.</b> Workflows that are not conversations. Teams that need Python, Go, Java or .NET. Load beyond what one database can take. Anyone who needs a mature product with a vendor behind the product.'),
      '<p class="note">Sources: <a href="https://docs.temporal.io/workflow-definition">Temporal workflow definition</a> · <a href="https://docs.temporal.io/workflow-execution/limits">Temporal limits</a> · <a href="https://docs.temporal.io/cloud/pricing">Temporal Cloud pricing</a> · <a href="https://docs.temporal.io/evaluate/cloud/actions">Temporal Cloud actions</a> · <a href="https://docs.temporal.io/develop/python/workflows/workflow-streams">Workflow Streams</a> · <a href="https://docs.temporal.io/develop/python/integrations/openai-agents">Temporal with the OpenAI Agents SDK</a></p>')
    return out

def nav(parts):
    out = []
    for n, (title, secs) in enumerate(parts, 1):
        entries = '\n'.join(f'<li><a href="#{sid}">{html.escape(label)}</a></li>' for sid, label in secs)
        out.append(f'<li class="tp"><a class="np" href="#{secs[0][0]}"><span class="pn">{n}</span>{html.escape(title)}</a>\n<ul>\n{entries}\n</ul>\n</li>')
    return '<nav class="toc" aria-label="Contents">\n<details open>\n<summary><span class="toc-k">Contents</span><span class="toc-now" aria-hidden="true"></span></summary>\n<ul class="parts">\n' + '\n'.join(out) + '\n</ul>\n</details>\n</nav>'

NAV_CSS = '''
/* the contents list: beside the page on a wide screen, the five parts always
   shown and only the part in view opened; on a narrow one a bar that stays
   at the top, names the section in view and opens the whole list over the
   page */
.layout { max-width: 1380px; margin-inline: auto; display: grid; grid-template-columns: minmax(0, 1fr); }
.toc { padding-block: 24px 0; padding-left: max(16px, env(safe-area-inset-left, 0px)); padding-right: max(16px, env(safe-area-inset-right, 0px)); font-family: var(--body); font-size: 14.5px; line-height: 1.3; }
.toc details { background: transparent; border: 0; }
.toc summary { cursor: pointer; font-family: var(--mono); font-weight: 600; font-size: 12px; letter-spacing: 0.1em; text-transform: uppercase; color: var(--commit); display: flex; align-items: baseline; gap: 12px; min-width: 0; }
.toc .toc-now { display: none; }
.toc ul { list-style: none; margin: 0; padding: 0; display: flex; flex-direction: column; }
.toc ul.parts { gap: 14px; }
.toc li.tp > ul { gap: 1px; margin-top: 6px; }
.toc a.np { display: flex; gap: 10px; align-items: baseline; font-family: var(--mono); font-size: 11px; letter-spacing: 0.12em; text-transform: uppercase; color: var(--muted); text-decoration: none; padding: 0; border: 0; }
.toc a.np .pn { font-weight: 600; color: var(--ink); min-width: 1ch; }
.toc a.np:hover { color: var(--ink); }
.toc li.tp.on > a.np { color: var(--ink); }
.toc a { display: block; padding: 4px 0 4px 12px; border-left: 1.5px solid var(--rule); color: var(--ink); text-decoration: none; }
.toc a:hover { border-left-color: var(--ink); }
.toc a.on { border-left-color: var(--commit); color: var(--commit); font-weight: 600; }
@media (max-width: 1239px) {
  .toc { position: sticky; top: 0; z-index: 5; padding: 0; background: var(--bg); border-bottom: 1px solid var(--rule); }
  .toc details { border: 0; background: transparent; position: relative; }
  .toc summary { padding: 11px max(16px, env(safe-area-inset-right, 0px)) 11px max(16px, env(safe-area-inset-left, 0px)); background: var(--bg); }
  .toc summary::-webkit-details-marker { display: none; }
  .toc summary { list-style: none; }
  .toc summary::before { content: ""; width: 0; height: 0; border-style: solid; border-width: 5px 0 5px 7px; border-color: transparent transparent transparent currentColor; align-self: center; flex: none; transition: transform 0.15s ease; }
  .toc details[open] summary::before { transform: rotate(90deg); }
  .toc .toc-now { display: block; flex: 1 1 auto; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-weight: 500; letter-spacing: 0; text-transform: none; color: var(--ink); font-family: var(--display); font-size: 15px; }
  .toc .toc-now:empty { display: none; }
  .toc ul.parts { position: absolute; left: 0; right: 0; top: 100%; max-height: min(70vh, 560px); overflow-y: auto; background: var(--surface); border-bottom: 1px solid var(--rule); box-shadow: 0 12px 28px rgba(0, 0, 0, 0.18); padding: 10px max(16px, env(safe-area-inset-right, 0px)) 18px max(16px, env(safe-area-inset-left, 0px)); gap: 12px; }
  .toc li.tp > ul { margin-top: 4px; }
  .toc a { padding-block: 7px; font-size: 15px; }
  .toc a.np { padding: 0; font-size: 11px; }
  section { scroll-margin-top: 52px; }
}
@media (max-width: 920px) {
  figure:has(> .plate)::before { content: "The figure scrolls sideways"; order: 1; font-family: var(--mono); font-size: 11px; letter-spacing: 0.1em; text-transform: uppercase; color: var(--muted); }
  figure:has(> .plate) > .plate { order: 0; }
  figure:has(> .plate) > :not(.plate) { order: 2; }
  .plate { scroll-snap-type: x proximity; }
}
.toc li.np { margin-top: 12px; font-size: 11px; letter-spacing: 0.12em; text-transform: uppercase; color: var(--muted); }
.toc a { display: block; padding: 3px 0 3px 10px; border-left: 2px solid var(--rule); color: var(--ink); text-decoration: none; }
.toc a:hover { border-left-color: var(--ink); }
.toc a.on { border-left-color: var(--commit); color: var(--commit); font-weight: 600; }
@media (min-width: 1240px) {
  /* The text column keeps its place: the first column is the old 262px plus
     whatever margin a wide window leaves. The panel sits centred between the
     window's left edge and the text. The text starts 16px into its column, or
     up to 35px once the column is wider than the page. */
  .layout { max-width: none; grid-template-columns: calc(max(0px, (100% - 1380px) / 2) + 262px) minmax(0, 1118px); }
  .toc { position: sticky; top: calc(env(safe-area-inset-top, 0px) + 0px); align-self: start; justify-self: center; max-height: 100vh; overflow-y: auto; padding-block: 56px 24px; padding-left: calc(16px + clamp(0px, (100vw - 1342px) / 2, 19px)); padding-right: 0; }
  .toc details { width: 224px; }
  .toc summary { display: none; }
  .toc li.tp:not(.on) > ul { display: none; }
}
.replay { align-items: center; gap: 8px 10px; }
.replay button { min-width: 64px; }
.replay button:disabled { opacity: 0.55; }
.replay .rp-seek { flex: 1 1 160px; min-width: 120px; max-width: 360px; accent-color: var(--commit); }
.replay .rp-count { font-family: var(--mono); font-size: 12px; color: var(--muted); font-variant-numeric: tabular-nums; min-width: 52px; }
.replay .rp-speed { font-family: var(--mono); font-size: 12px; color: var(--muted); display: flex; align-items: center; gap: 6px; margin-left: auto; }
.replay select { font-family: var(--mono); font-size: 13px; color: var(--ink); background: var(--surface); border: 1.5px solid var(--ink); padding: 7px 8px; }
.rp-say { display: block; font-family: var(--mono); font-size: 13.5px; line-height: 1.5; min-height: 3em; }
.cells li.warn { background: var(--flight-soft); box-shadow: inset 3px 0 0 var(--flight); }
.cells li.warn span { color: var(--ink); }
.cells li.warn .tag { color: var(--flight); font-weight: 600; }
.mx.plain td, .mx.plain th { font-variant-numeric: tabular-nums; }
table.mx.plain { min-width: 620px; }
table.mx.wide { min-width: 760px; font-size: 14.5px; line-height: 1.45; }
.mx.wide td { min-width: 240px; color: var(--ink); }
.mx.wide th[scope="row"] { width: 190px; min-width: 190px; }
'''
NAV_JS = '''
(function () {
  var KEY = 'arbor.replay.ms';
  var players = [];
  function saved() { try { return +localStorage.getItem(KEY) || 0; } catch (e) { return 0; } }
  function save(v) { try { localStorage.setItem(KEY, String(v)); } catch (e) {} }
  Array.prototype.forEach.call(document.querySelectorAll('figure[data-player]'), function (fig) {
    var els = Array.prototype.slice.call(fig.querySelectorAll('[data-f]'));
    var q = function (c) { return fig.querySelector(c); };
    var say = q('.rp-say'), play = q('.rp-btn'), back = q('.rp-back'), next = q('.rp-next');
    var seek = q('.rp-seek'), count = q('.rp-count'), speed = q('.rp-speed select'), src = q('.rp-lines');
    if (!say || !play || !src) return;
    var lines;
    try { lines = JSON.parse(src.textContent); } catch (e) { return; }
    var last = lines.length - 1, f = last, timer = null;
    function label() { play.textContent = timer ? 'Pause' : (f >= last ? 'Replay' : 'Play'); }
    function show(n) {
      f = Math.max(0, Math.min(last, n));
      els.forEach(function (el) {
        var from = +el.getAttribute('data-f');
        var until = el.hasAttribute('data-u') ? +el.getAttribute('data-u') : 99;
        el.classList.toggle('off', f < from || f > until);
      });
      say.textContent = lines[f];
      if (seek) seek.value = String(f);
      if (count) count.textContent = f + ' / ' + last;
      if (back) back.disabled = f <= 0;
      if (next) next.disabled = f >= last;
      label();
    }
    function stop() { clearInterval(timer); timer = null; label(); }
    function ms() { return (speed && +speed.value) || 3000; }
    function start() {
      if (f >= last) show(0);
      clearInterval(timer);
      timer = setInterval(function () { show(f + 1); if (f >= last) stop(); }, ms());
      label();
    }
    play.addEventListener('click', function () { if (timer) stop(); else start(); });
    if (back) back.addEventListener('click', function () { stop(); show(f - 1); });
    if (next) next.addEventListener('click', function () { stop(); show(f + 1); });
    if (seek) seek.addEventListener('input', function () { stop(); show(+seek.value); });
    if (speed) {
      var v = saved();
      if (v) speed.value = String(v);
      speed.addEventListener('change', function () {
        save(speed.value);
        players.forEach(function (p) { p.setSpeed(speed.value); });
      });
    }
    players.push({ setSpeed: function (v) { if (speed) speed.value = String(v); if (timer) start(); } });
    show(last);
  });
})();
(function () {
  var links = Array.prototype.slice.call(document.querySelectorAll('.toc li.tp > ul a'));
  var parts = Array.prototype.slice.call(document.querySelectorAll('.toc li.tp'));
  if (!links.length) return;
  if (parts.length) parts[0].classList.add('on');
  var det = document.querySelector('.toc details');
  var wide = window.matchMedia('(min-width: 1240px)');
  function fit() { if (det) det.open = wide.matches; }
  fit();
  if (wide.addEventListener) wide.addEventListener('change', fit);
  links.forEach(function (a) { a.addEventListener('click', function () { if (det && !wide.matches) det.open = false; }); });
  if (!('IntersectionObserver' in window)) return;
  var byId = {};
  links.forEach(function (a) { byId[a.getAttribute('href').slice(1)] = a; });
  var seen = {};
  var io = new IntersectionObserver(function (es) {
    es.forEach(function (e) { seen[e.target.id] = e.isIntersecting; });
    var first = null;
    Object.keys(byId).forEach(function (id) { if (!first && seen[id]) first = id; });
    links.forEach(function (a) { a.classList.toggle('on', a === byId[first]); });
    var now = document.querySelector('.toc .toc-now');
    if (now) now.textContent = first && byId[first] ? byId[first].textContent : '';
    var onPart = first && byId[first] ? byId[first].closest('li.tp') : null;
    parts.forEach(function (p) { p.classList.toggle('on', p === onPart); });
  }, { rootMargin: '-10% 0px -70% 0px' });
  Object.keys(byId).forEach(function (id) { var el = document.getElementById(id); if (el) io.observe(el); });
})();
'''
