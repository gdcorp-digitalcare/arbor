import re, html, sys, os
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import tables as TB
import wording as WD
import more as MR
SRC, OUT = sys.argv[1], sys.argv[2]
s = open(SRC).read()

# ---------- helpers for the new figures ----------
def box(x, y, w, h, title, sub=None, cls='s-box', tcls=''):
    cx = x + w / 2
    o = f'<rect class="{cls}" x="{x}" y="{y}" width="{w}" height="{h}" rx="2"/>'
    if sub is None:
        o += f'<text class="t-h {tcls}" x="{cx}" y="{y + h/2 + 5}" text-anchor="middle">{html.escape(title)}</text>'
    else:
        o += f'<text class="t-h {tcls}" x="{cx}" y="{y + 22}" text-anchor="middle">{html.escape(title)}</text>'
        o += f'<text class="t-s t-m" x="{cx}" y="{y + 40}" text-anchor="middle">{html.escape(sub)}</text>'
    return o
def arr(x1, y1, x2, y2, cls='ln', mk='ah', both=False):
    st = f' marker-start="url(#{mk})"' if both else ''
    return f'<line class="{cls}" x1="{x1}" y1="{y1}" x2="{x2}" y2="{y2}" marker-end="url(#{mk})"{st}/>'
def poly(pts, cls='ln', mk='ah'):
    return f'<polyline class="{cls}" points="{" ".join(f"{x},{y}" for x, y in pts)}" marker-end="url(#{mk})"/>'
def lbl(x, y, t, anchor='middle', cls='t-s'):
    return f'<text class="{cls}" x="{x}" y="{y}" text-anchor="{anchor}">{html.escape(t)}</text>'
def badge(x, y, n):
    return f'<circle class="bdg" cx="{x}" cy="{y}" r="9"/><text class="bdg-t" x="{x}" y="{y + 4}" text-anchor="middle">{n}</text>'
def G(f, *items):
    return f'<g data-f="{f}">' + ''.join(items) + '</g>'
def svg(w, h, label, body):
    return f'<svg viewBox="0 0 {w} {h}" role="img" aria-label="{html.escape(label)}">\n' + '\n'.join(body) + '\n</svg>'

# ---------- figure: the support session ----------
A = []
A += [f'<rect class="s-ghost" x="184" y="14" width="712" height="498" rx="2"/>', lbl(198, 33, "DAN'S PARTITION: EVERY CONVERSATION HE HAS", 'start', 't-cap')]
A += [f'<rect class="s-soft" x="204" y="46" width="672" height="330" rx="2"/>', lbl(218, 65, 'ONE SESSION', 'start', 't-cap')]
A += [lbl(83, 140, 'ROLE: CUSTOMER', 'middle', 't-cap'), box(16, 150, 134, 52, 'Dan', 'customer', 's-box')]
A += [box(228, 150, 140, 52, 'front', 'plain actor: routes'), box(440, 150, 160, 52, 'assistant', 'agent, fast model'), box(700, 150, 152, 52, 'copilot', 'agent, smart model')]
A += [box(440, 292, 160, 52, 'refund check', 'subagent'), box(228, 292, 140, 52, 'lifecycle', 'plain actor: timers')]
A += [box(228, 420, 300, 62, 'shared memory', "notes on Dan, kept between sessions", 's-commit')]
A += [G(1, arr(150, 166, 226, 166), arr(228, 186, 152, 186), arr(368, 166, 438, 166), arr(440, 186, 370, 186), badge(298, 134, 1))]
A += [G(2, arr(505, 202, 505, 290), arr(535, 292, 535, 204), lbl(497, 240, 'starts it,', 'end'), lbl(497, 254, 'corrects it', 'end'), lbl(543, 247, 'reports progress', 'start'), badge(520, 270, 2))]
A += [G(3, '<path class="ln" d="M 560 150 C 560 96, 740 96, 740 150" marker-end="url(#ah)"/>', lbl(650, 100, 'reads along'), arr(700, 176, 602, 176), lbl(651, 168, 'whispers'), badge(651, 194, 3))]
A += [G(4, lbl(997, 140, 'ROLE: STAFF', 'middle', 't-cap'), box(930, 150, 134, 52, 'Jane', 'support staff', 's-box'), arr(930, 166, 854, 166), arr(852, 186, 928, 186), badge(812, 134, 4))]
A += [G(5, poly([(600, 318), (997, 318), (997, 204)], 'ln-flight', 'ah-flight'), lbl(742, 310, 'a held call: approve the credit?'), badge(630, 318, 5))]
A += [G(6, arr(298, 292, 298, 204), lbl(308, 251, 'sets the route', 'start'), badge(282, 247, 6))]
A += [G(7, box(576, 420, 276, 62, 'the next session', 'starts when Dan writes again'), arr(378, 378, 378, 418, both=True), lbl(388, 403, 'reads, writes', 'start'), arr(528, 451, 574, 451), badge(552, 436, 7))]
figA = svg(1080, 526, "One support session inside the customer's partition. Dan, a customer, talks to front, an exposed plain actor that routes him to the assistant agent. The assistant starts and corrects a refund-check subagent, which reports progress. A copilot agent reads along and whispers to the assistant. Jane, support staff, joins in her role and talks privately with the copilot, exposed to staff. The subagent's credit is a held call that waits for Jane's approval. A lifecycle actor sets where front routes Dan. Notes on Dan are kept in shared memory for his next session.", A)
LINES_A = ["One support conversation, in seven steps.",
  "1. Dan writes in. The plain actor front passes the message to the assistant, which answers.",
  "2. The assistant starts a subagent to check the refund rules, and keeps talking to Dan.",
  "3. The copilot has been reading along. A private suggestion goes to the assistant. Dan never sees that message.",
  "4. Jane joins the same session as staff, and talks to the copilot in private.",
  "5. The subagent wants to issue a credit. The call waits for Jane's approval.",
  "6. Jane takes over. The lifecycle actor tells front to send Dan's messages to Jane.",
  "7. Dan writes again the next morning. A new session starts, and the notes from today are there.",
  "One session, two people, three agents and two plain actors."]

# ---------- figure: the RPG ----------
B = []
B += [f'<rect class="s-ghost" x="164" y="100" width="900" height="420" rx="2"/>', lbl(1050, 515, 'THE CAMPAIGN: ONE PARTITION', 'end', 't-cap')]
B += [f'<rect class="s-soft" x="180" y="126" width="560" height="378" rx="2"/>', lbl(194, 494, 'ONE EVENING: ONE SESSION', 'start', 't-cap')]
for i, (n, x) in enumerate([('Ana', 200), ('Ben', 390), ('Cy', 580)]):
    B += [box(x, 24, 130, 50, n, 'player')]
    B += [arr(x + 45, 74, x + 45, 168, both=True), box(x, 170, 90, 52, 'whisper', f"{n}'s line")]
    B += [arr(x + 110, 74, x + 110, 288, both=True)]
B += [lbl(253, 92, 'private', 'start'), lbl(318, 252, 'at the table', 'start')]
B += [box(825, 24, 180, 50, 'Dee', 'game master, a person')]
B += [box(200, 290, 510, 52, 'table', 'agent: narrates for everyone')]
B += [poly([(915, 74), (915, 316), (712, 316)]), lbl(905, 250, 'steers the story', 'end')]
B += [arr(440, 342, 440, 408), arr(470, 410, 470, 344), lbl(432, 380, 'starts it', 'end'), lbl(478, 380, 'its line', 'start'), box(380, 410, 150, 52, 'npc', 'subagent, one scene')]
B += [box(780, 336, 262, 46, 'character sheets', 'each owned by its player'), box(780, 390, 262, 46, 'world note', 'every agent, every evening', 's-commit'), box(780, 444, 262, 46, 'secrets note', 'table and whispers only', 's-commit')]
figB = svg(1080, 534, "A tabletop game. Three players, Ana, Ben and Cy, each have a private whisper agent of their own and all speak to one table agent that narrates for everyone. Dee, the human game master, steers the story. The table starts an npc subagent for one scene. The evening is one session inside the campaign's partition, which also holds the character sheets, a world note every agent sees and a secrets note only the table and whispers see.", B)

# ---------- figure: subagent messaging ----------
D = []
def life(x, name):
    return [f'<rect class="s-box" x="{x-58}" y="40" width="116" height="30" rx="2"/>', lbl(x, 60, name, 'middle', 't-b'), f'<line class="ln-muted" x1="{x}" y1="70" x2="{x}" y2="334"/>']
def msg(x1, x2, y, t, cls='ln', mk='ah'):
    return arr(x1, y, x2 + (2 if x2 < x1 else -2), y, cls, mk) + lbl((x1 + x2) / 2, y - 6, t)
D += [lbl(16, 24, 'CALL AND RETURN', 'start', 't-cap'), lbl(576, 24, 'ARBOR: EACH AGENT HAS AN INBOX', 'start', 't-cap'), '<line class="ln-muted" x1="540" y1="16" x2="540" y2="340"/>']
for x, n in [(74, 'user'), (254, 'parent agent'), (434, 'subagent'), (634, 'user'), (834, 'parent agent'), (1014, 'subagent')]: D += life(x, n)
D += [G(1, msg(74, 254, 100, 'a question'), msg(634, 834, 100, 'a question'))]
D += [G(2, msg(254, 434, 126, 'call'), '<rect class="s-flight" x="248" y="126" width="12" height="130"/>', '<rect class="s-commit" x="428" y="126" width="12" height="130"/>', lbl(268, 214, 'waits', 'start', 't-s c-flight'),
        msg(834, 1008, 122, 'start: the task'), '<rect class="s-commit" x="1008" y="122" width="12" height="170"/>')]
D += [G(3, msg(834, 634, 146, 'working on it'))]
D += [G(4, msg(74, 246, 180, 'a second message', 'ln-flight', 'ah-flight'), msg(1008, 834, 180, 'progress: 2 of 3 found'))]
D += [G(5, msg(634, 834, 208, 'only this year, please'))]
D += [G(6, msg(834, 1008, 232, 'correction: 2026 only'))]
D += [G(7, msg(434, 254, 256, 'result'), msg(1008, 834, 292, 'report'))]
D += [G(8, msg(254, 74, 296, 'answer'), msg(834, 634, 318, 'answer'))]
figD = svg(1080, 350, "Two sequence diagrams. With call and return, the parent agent calls a subagent and waits; a second message from the user waits too until the result comes back. In Arbor the parent starts the subagent and replies to the user at once; the subagent sends progress, the user sends a change, the parent sends the subagent a correction, and the report arrives later.", D)
LINES_D = ["The same request, handled two ways.",
  "The user asks a question.",
  "The parent hands the task to a subagent. On the left, the parent now waits.",
  "On the right, the parent answers the user at once and ends the turn.",
  "The subagent on the right reports progress. On the left, a second message from the user has to wait.",
  "On the right, the user changes the request, and the parent is free to hear the change.",
  "The parent sends the subagent a correction while the subagent is still working.",
  "Both subagents finish. Only the one on the right received the correction.",
  "Both parents answer.",
  "On the left the change arrived too late to matter. On the right the subagent was corrected mid-task."]

# ---------- figure: partitions and memory ----------
E = []
E += [lbl(16, 24, 'ONE APP, TWO PARTITIONS', 'start', 't-cap')]
E += [lbl(16, 86, 'Dan', 'start', 't-b')]
for x, w, t in [(110, 90, 'Mon'), (250, 70, 'Tue'), (390, 90, 'Fri')]:
    E += [f'<rect class="s-box" x="{x}" y="66" width="{w}" height="30" rx="2"/>', lbl(x + w / 2, 85, t)]
E += [lbl(285, 54, 'opened by a schedule'), '<rect class="s-commit" x="110" y="106" width="370" height="8"/>', lbl(110, 132, 'notes for Dan: kept across all three sessions', 'start', 't-s t-m')]
E += [lbl(16, 196, 'Eve', 'start', 't-b')]
for x, w, t in [(150, 110, 'Mon'), (340, 80, 'Thu')]:
    E += [f'<rect class="s-box" x="{x}" y="176" width="{w}" height="30" rx="2"/>', lbl(x + w / 2, 195, t)]
E += ['<rect class="s-commit" x="110" y="216" width="370" height="8"/>', lbl(110, 242, 'notes for Eve', 'start', 't-s t-m')]
E += ['<rect class="s-commit" x="110" y="276" width="370" height="8"/>', lbl(110, 302, 'one note for the whole app: house_style', 'start', 't-s t-m')]
E += ['<line class="ln-muted" x1="540" y1="16" x2="540" y2="310"/>', lbl(576, 24, 'WHERE A NOTE REACHES', 'start', 't-cap')]
colx = 676; cw = 78; rowy = 66; rh = 64
for c, n in enumerate(['one actor', 'definition', 'a subtree', 'a group', 'everyone']):
    E += [lbl(colx + cw * c + cw / 2, 56, n)]
for r, n in enumerate(['one session', 'a partition', 'the app']):
    E += [lbl(576, rowy + rh * r + rh / 2 + 4, n, 'start', 't-b')]
filled = {(0, 0): ['working', 'memory'], (0, 2): ['tone'], (1, 3): ['secrets'], (1, 4): ['world'], (2, 4): ['house_style']}
for r in range(3):
    for c in range(5):
        x = colx + cw * c; y = rowy + rh * r
        cls = 's-commit' if (r, c) in filled else 's-cell'
        E += [f'<rect class="{cls}" x="{x}" y="{y}" width="{cw}" height="{rh}"/>']
        for i, t in enumerate(filled.get((r, c), [])):
            n = len(filled[(r, c)])
            E += [lbl(x + cw / 2, y + rh / 2 + 4 + (i - (n - 1) / 2) * 14, t, 'middle', 't-s t-b')]
E += [lbl(576, 284, 'five notes from the sample apps, each at its scope', 'start', 't-s t-m')]
figE = svg(1080, 318, "Left: one app with two partitions, Dan and Eve. Each has several sessions over a week, one of Dan's opened by a schedule, and a set of notes kept across all of that partition's sessions; one note belongs to the whole app. Right: a grid of how far a note reaches, one session, a partition or the app, by who sees it, one actor, a definition, a subtree, a group or everyone, with five example notes placed in it.", E)

# ---------- syntax highlighting ----------
TS = re.compile(r"(?P<cm>//[^\n]*)|(?P<st>'(?:\\.|[^'\\\n])*'|\"(?:\\.|[^\"\\\n])*\")|(?P<kw>\b(?:import|from|export|default|const|let|as|async|await|return|if|for|of|new|true|false|null)\b)|(?P<nu>\b\d+\b)|(?P<fn>\b[A-Za-z_]\w*(?=\())|(?P<pr>\b[A-Za-z_]\w*(?=:))")
SH = re.compile(r"(?P<cm>(?m:^)#[^\n]*)|(?P<st>'[^'\n]*'|\"[^\"\n]*\")|(?P<pr>(?<=\s)--?[A-Za-z][\w-]*)|(?P<fn>(?:(?m:^)|(?<=\s))(?:\.{1,2}/)?(?:arbor|gh|tar|cd)\b)")
def hl(code, pat):
    out, i = [], 0
    for m in pat.finditer(code):
        out.append(html.escape(code[i:m.start()], quote=False))
        out.append(f'<span class="k-{m.lastgroup}">{html.escape(m.group(0), quote=False)}</span>')
        i = m.end()
    out.append(html.escape(code[i:], quote=False))
    return ''.join(out)
def pre(code, lang):
    return '<pre class="code">' + hl(code.strip('\n'), TS if lang == 'ts' else SH) + '</pre>'

CARE = """
// examples/care-ts/app.ts, trimmed
import { agent, bundle, fromVar } from '@arbor/sdk';

const researcher = agent('researcher', {
  instructions: fromVar('RESEARCHER_PROMPT'),
  model: 'fast',
});

const front = agent('front', {
  instructions: fromVar('FRONT_PROMPT'),
  model: 'fast',
})
  .tools('billing.lookup')
  .subagents(researcher);

export default bundle({
  app: 'care',
  roots: [front],
  session: { exposed: [front] },
});
"""
RPG = """
// examples/seed/13-campaign/app.ts, trimmed
const table = agent('table', { instructions: TABLE })
  .participants(['player', 'dm'])
  .subagents({
    template: npc,
    when: 'a player speaks to a character',
  });

const whisper = agent('whisper', { instructions: WHISPER })
  .participants(['player'])
  .instance('participant');   // one private line per player

export default bundle({
  app: 'seed-campaign',
  roots: [table, whisper],
  session: {
    roles: {
      dm: { max: 1, principal: true },
      player: { max: 6 },
    },
    partition: { by: 'campaign', from: 'input' },  // every evening of one campaign
    exposed: [table, whisper],
  },
  uses: {
    memory: {
      groups: { narrator: [table, whisper] },
      notes: {
        world: { across: 'partition' },
        secrets: { across: 'partition', among: 'narrator' },
      },
    },
  },
});
"""
FORK = """
# ask what-if: copy session s-1 as it stood after
# position 42 with a new prompt, the original's tool
# answers from its record, the revision unchanged
# beside it; every eval that fires grades both copies
arbor quality probe add --session s-1 --at 42 --base \\
  --prompt support=prompts/support-v2.md \\
  --intercept tool=recorded

# make it formal: the change becomes candidate c1, the
# point its first case; gather more cases by an eval's
# condition, run, read the grid, promote or abandon
arbor quality probe formalize <probe>
arbor quality experiment run <id>
arbor quality experiment report <id>

# any two sessions side by side, from where they part
arbor session compare --session s-1 --with s-2
"""
TRY = """
# the binary, for an Apple-silicon Mac
gh release download v0.1.0 -R loaapp/arbor -p '*darwin-arm64*'
tar -xzf arbor-v0.1.0-darwin-arm64.tar.gz

# a project, and its local node
./arbor init --name hello && cd hello
../arbor dev watch

# in a second terminal, from the project
../arbor session chat --text "hello" \\
  --session "$(../arbor session open)"
# hello: hello
"""

# ---------- take the existing sections apart ----------
def sec(i):
    m = re.search(r'<section id="%s">.*?</section>' % i, s, re.S)
    assert m, i
    return m.group(0)
def fig(i, n=0):
    return re.findall(r'<figure>.*?</figure>', sec(i), re.S)[n]
head = s[:s.index('<div class="page">')]
script = s[s.index('<script>'):]
path_ol = re.search(r'<ol class="path">.*?</ol>', sec('change'), re.S).group(0)
cells_inside = re.search(r'<ul class="cells">.*?</ul>', sec('inside'), re.S).group(0)
cells_lineage = re.search(r'<ul class="cells">.*?</ul>', sec('lineage'), re.S).group(0)
cells_limits = re.search(r'<ul class="cells">.*?</ul>', sec('limits'), re.S).group(0)
lists_status = re.search(r'<div class="lists">.*?</div>\s*</div>\s*</div>', sec('status'), re.S)
status_body = sec('status')[sec('status').index('<div class="lists">'):sec('status').rindex('</section>')]
compare_body = sec('compare')
compare_body = compare_body[compare_body.index('<ul class="legend"'):compare_body.rindex('</section>')]
terms_dl = re.search(r'<dl class="terms">.*?</dl>', sec('terms'), re.S).group(0)
step_fig = fig('step')

# ---------- css ----------
css_add = '''
/* parts, steps, code */
.part { font-family: var(--mono); font-size: 12px; letter-spacing: 0.14em; text-transform: uppercase; color: var(--muted); margin: 0; padding-top: 14px; border-top: 1.5px solid var(--ink); max-width: none; }
ol.steps { margin: 0; padding: 0; list-style: none; counter-reset: st; display: grid; grid-template-columns: repeat(auto-fit, minmax(300px, 1fr)); gap: 12px 36px; font-size: 16px; line-height: 1.5; }
ol.steps li { min-width: 0; counter-increment: st; display: grid; grid-template-columns: 22px 1fr; gap: 10px; }
ol.steps li::before { content: counter(st); width: 20px; height: 20px; border-radius: 50%; background: var(--ink); color: var(--bg); font-family: var(--mono); font-size: 11px; font-weight: 600; display: grid; place-items: center; margin-top: 2px; }
svg .bdg { fill: var(--ink); }
svg .bdg-t { fill: var(--bg); font-size: 11px; font-weight: 600; }
svg .s-cell { fill: var(--surface); stroke: var(--rule); stroke-width: 1; }
pre.code { font-size: 12.5px; }\nfigure.shot img { display: block; width: 100%; height: auto; border: 1px solid var(--rule); background: #232323; }\npre.out { color: var(--muted); }\npre.out b { color: var(--ink); font-weight: 500; }
pre.code .k-cm { color: var(--muted); }
pre.code .k-kw { color: var(--syn-kw); }
pre.code .k-st { color: var(--syn-str); }
pre.code .k-fn { color: var(--syn-fn); }
pre.code .k-pr { color: var(--syn-prop); }
pre.code .k-nu { color: var(--syn-num); }
details.fw { border-bottom: 1px solid var(--rule); }
details.fw summary { cursor: pointer; padding: 12px 0; font-family: var(--display); font-weight: 700; font-size: 18px; }
details.fw > div { padding: 0 0 16px; display: flex; flex-direction: column; gap: 10px; font-size: 16px; }
'''
head = head.replace('dl.terms {', css_add.lstrip('\n') + 'dl.terms {', 1)
head = head.replace('min-width: 1000px;', 'min-width: 1010px;').replace('width: 206px; min-width: 206px;', 'width: 178px; min-width: 178px;').replace('.mx td { min-width: 108px; }', '.mx td { min-width: 100px; }').replace('table.mx { border-collapse: separate; border-spacing: 0; min-width: 1010px; width: 100%; font-size: 13.5px;', 'table.mx { border-collapse: separate; border-spacing: 0; min-width: 1010px; width: 100%; font-size: 13px;')
head = head.replace('--mono: "IBM Plex Mono", ui-monospace, "SF Mono", Menlo, monospace;\n}', '--mono: "IBM Plex Mono", ui-monospace, "SF Mono", Menlo, monospace;\n  --syn-kw: #6A3FB8; --syn-str: #0E6F64; --syn-fn: #8F4E08; --syn-prop: #2A5CA6; --syn-num: #A8336B;\n}', 1)
dark = '--lost: #F07E6C; --lost-soft: #3F201B;'
assert head.count(dark) == 2
head = head.replace(dark, dark + '\n    --syn-kw: #B9A2F2; --syn-str: #6CCFC2; --syn-fn: #E7B869; --syn-prop: #8FB6EE; --syn-num: #EE8FBB;')
# headings a little smaller and less tight now that they are plain
head = head.replace('font-size: clamp(30px, 4.6vw, 46px); line-height: 1.04; letter-spacing: -0.025em; margin: 0; max-width: 20ch;', 'font-size: clamp(26px, 3.6vw, 36px); line-height: 1.12; letter-spacing: -0.02em; margin: 0; max-width: 30ch;')
head = head.replace('.lede { font-family: var(--display); font-weight: 500; font-size: clamp(24px, 3.4vw, 36px); line-height: 1.15; letter-spacing: -0.015em; max-width: 22ch;', '.lede { font-family: var(--display); font-weight: 500; font-size: clamp(22px, 3vw, 32px); line-height: 1.2; letter-spacing: -0.015em; max-width: min(30ch, 100%);')

def F(svgmarkup, caption):
    return f'<figure>\n<div class="plate">\n{svgmarkup}\n</div>\n<figcaption>{caption}</figcaption>\n</figure>'
def SHOT(name, w, h, alt, caption):
    return f'<figure class="shot">\n<img src="shots/{name}.png" width="{w}" height="{h}" alt="{html.escape(alt)}" loading="lazy">\n<figcaption>{caption}</figcaption>\n</figure>'
def CONTROLS(key, lines):
    import json
    n = len(lines) - 1
    return (f'<div class="replay" role="group" aria-label="Replay controls">'
            f'<button type="button" class="rp-back" id="back-{key}" aria-label="Previous step">Back</button>'
            f'<button type="button" class="rp-btn" id="play-{key}">Replay</button>'
            f'<button type="button" class="rp-next" id="next-{key}" aria-label="Next step" disabled>Next</button>'
            f'<input type="range" class="rp-seek" id="seek-{key}" min="0" max="{n}" step="1" value="{n}" aria-label="Step">'
            f'<span class="rp-count">{n} / {n}</span>'
            f'<label class="rp-speed">Speed <select id="speed-{key}"><option value="5500">Slow</option><option value="3000" selected>Normal</option><option value="1500">Fast</option></select></label>'
            f'</div>\n<output class="rp-say" aria-live="polite">{html.escape(lines[-1])}</output>\n'
            f'<script type="application/json" class="rp-lines">{json.dumps(lines)}</script>')
def FP(key, svgmarkup, caption, lines, ms=0):
    return f'<figure data-player>\n<div class="plate">\n{svgmarkup}\n</div>\n' + CONTROLS(key, lines) + f'\n<figcaption>{caption}</figcaption>\n</figure>'
def S(i, title, *parts):
    return f'<section id="{i}">\n  <h2>{title}</h2>\n' + '\n'.join(parts) + '\n</section>\n'
def P(*ps):
    return '<div class="prose">\n' + '\n'.join(f'    <p>{p}</p>' for p in ps) + '\n  </div>'

header = '''<header class="top">
  <h1>Arbor</h1>
  <p class="lede">Arbor runs conversations in which several people and several AI agents work together, for an hour or for months, with nothing lost along the way.</p>
  <div class="intro">
    <p>Most agent frameworks are built around one agent answering one user. Real work is rarely like that. A support case involves a customer, an assistant, a member of staff and the systems they all use. A game involves a table of players. The conversation runs for days, people come and go, and somebody has to pay for it.</p>
    <p>Arbor treats that whole situation as one <b>session</b>. People join it in roles and see only what is meant for them. The agents inside it send each other messages while they work. Everything that happens is saved as it happens, so a session survives crashes and deploys, stays inside its budget, and can be copied at any point to try something different.</p>
  </div>
  <ul class="claims">
    <li><b>Several people in one session</b>Each person joins in a role, sees only what is addressed to them, and can have an agent of their own. <a href="#support">Support example</a></li>
    <li><b>Agents that message each other while they work</b>A parent can correct a subagent halfway through a task, and a subagent can report progress before it finishes. <a href="#subagents">How it works</a></li>
    <li><b>Any session can be copied at any point</b>Continue the copy with a different prompt, model or tool, for one step or to the end, and compare the two. <a href="#fork">Forking</a></li>
    <li><b>Partitions, shared memory and schedules are included</b>Group sessions by customer or campaign, share notes at the scope you choose, and run things on a timer. <a href="#shared">What is built in</a></li>
    <li><b>A crash loses at most one step</b>Each step is saved before the next begins, and a session that is waiting uses no compute. <a href="#crash">Crash recovery</a></li>
    <li><b>Spending is exact and can be capped</b>The cost of a model call is saved together with its result. <a href="#step">What a step saves</a></li>
  </ul>
  <p class="note">The screenshots show Arbor's own console. They were taken on 5 November 2026 from real runs of the sample apps on release v0.1.0, with a small open-weights model.</p>
</header>
'''

legend = '''<ul class="legend" aria-label="Colors used in the figures">
    <li><span class="sw commit"></span>saved</li>
    <li><span class="sw flight"></span>running or waiting, not saved yet</li>
    <li><span class="sw lost"></span>lost or returned</li>
  </ul>'''

support = S('support', 'Example: a support conversation',
  P('A customer talks to an assistant. A member of staff joins the same conversation with an assistant of their own, approves a credit, and then takes over. This is the app Arbor was field-tested with. The figure shows one session, and the numbers match the steps below it.'),
  FP('support', figA, 'People are outside the session and reach only the actors the app <b>exposes</b>. Each exposed actor declares the roles it admits. Everything inside is an actor. Three are agents, which call a model. Two are plain code and never call one.', LINES_A, 1900),
  '''<ol class="steps">
    <li><span>Dan writes in. <code>front</code> passes his message to the assistant, which answers him.</span></li>
    <li><span>The assistant starts a subagent to check the refund rules and keeps talking to Dan while it works. It can send the subagent a correction at any time.</span></li>
    <li><span>The copilot has been reading the conversation. It sends the assistant a private suggestion. Dan never sees it.</span></li>
    <li><span>Jane joins the same session as staff. She reads the conversation and talks to the copilot in private.</span></li>
    <li><span>The subagent wants to issue a credit. That call waits until Jane approves it, and the record shows that she did.</span></li>
    <li><span>Jane takes over. The lifecycle actor tells <code>front</code> to send Dan's messages to her from now on.</span></li>
    <li><span>Dan writes again the next morning. His message starts a new session in his partition, and the notes from today are already there.</span></li>
  </ol>''',
  '''<ul class="cells">
    <li><b class="h">Roles and what each sees</b><span>The app declares its roles. A message can be addressed to one person or one role, and nobody else can read it, whatever the app's code does.</span></li>
    <li><b class="h">More than one way in</b><span>Dan and Jane enter the same session in different roles and talk to different actors, each exposed to that role. Neither agent is a tool of the other.</span></li>
    <li><b class="h">Approvals that wait</b><span>A call that needs a person is held. It can wait minutes or days, across restarts, and it is answered by whoever it was addressed to.</span></li>
    <li><b class="h">Plain code beside the agents</b><span>Routing, timers and status labels are ordinary actors with no model call. The staff queue is a filter over those labels.</span></li>
  </ul>''',
  SHOT('held-chat', 2100, 1312, "Arbor's console showing a session in the state waiting on approval. A customer asked for a refund of 250 dollars. A panel says the front agent wants to call refund, gives the reason and the arguments, and offers Deny and Approve buttons.", "A held call in Arbor's console. This is the sample app for approvals: a refund over $100 waits for a member of staff, and the session's status says so. The customer sees that the refund is waiting, without the arguments."))

rpg = S('rpg', 'Example: a tabletop game for several players',
  P('The same pieces make a multiplayer game. Each evening of play is one session. The campaign is the partition, so the world and the character sheets carry over from one evening to the next. This figure combines two of the sample apps in the repository.'),
  F(figB, 'Each player has two lines into the game: the shared table and a private <code>whisper</code> agent that only they can talk to. The table and the whispers share a secrets note that the players\' side never sees. Players can speak at any time, since each message simply lands in an inbox.'),
  SHOT('camp-actors', 2100, 1123, "Arbor's console, Actors tab, for a running game session in the partition ashfall. Three participants are listed: a game master and the players Ana and Ben. A graph shows the gateway leading to the table agent, a whisper agent with one instance per participant, and an npc subagent started by the table. A side table lists each actor's status and spend.", "The same game running on Arbor, in the console that ships in the binary. The header shows the partition, the three participants and the spend against the session's budget. The graph is drawn from the app's own declaration."),
  SHOT('camp-chat', 2100, 1312, "The Chat tab of the same session. The player Ana asks the old miller what he saw. The record shows the table agent calling spawn, an npc being started, and a report coming back from the subagent named old miller, followed by the table's narration.", "The conversation, as an operator sees it. Ana's question made the table start a subagent to voice the miller. The subagent's report came back as a message, and the table wrote the narration from that report."),
  '''<div class="two">
    <div class="prose">
      <p>The code here is most of what it takes. The prompts and the note descriptions are left out. One line makes a private agent per player. One line makes the campaign a partition. The memory block says which notes exist, how far each reaches, and which agents see it.</p>
      <p>Character sheets come from the artifacts module. A player is granted the right to create a sheet and then owns it. The narrator changes hit points with a small patch, and every version is kept.</p>
      <p>A dice roll is a tool call that the player's own browser answers. The narrator's rolls draw on a seeded random source, so a copied session can replay them exactly.</p>
    </div>
''' + pre(RPG, 'ts') + '''
  </div>''')

use_legend = """<ul class="legend" aria-label="Marks used in the table">
    <li><i class="v y"></i>built in</li>
    <li><i class="v p"></i>partly</li>
    <li><i class="v n"></i>you build it</li>
    <li><i class="tag-h">paid</i>needs the vendor's hosted or licensed product</li>
    <li><i class="tag-u">n/d</i>not documented, which is not the same as no</li>
  </ul>"""
details = '\n'.join(f'<details class="fw"><summary>{html.escape(n)}</summary><div><p><b>The support conversation.</b> {html.escape(a)}</p><p><b>The game.</b> {html.escape(b)}</p></div></details>' for n, a, b in TB.DETAILS)
others = S('others', 'Building the same two apps on other frameworks',
  P('Both apps can be built on any of these. The question is how much of the work the framework does. Each row is something the two examples need. Each cell says what the framework gives you for it, from that project\'s own public documentation, read on 5 November 2026.'),
  use_legend,
  '<figure>\n<div class="plate mxwrap" tabindex="0" role="region" aria-label="What each framework provides for the two example apps; scrolls sideways">\n' + TB.table(TB.USE, TB.USE_NAMES, 'The apps need') + '\n</div>\n<figcaption>Where a cell says Agent Server, the feature is in LangGraph\'s deployment server and not in the open library. Running that server yourself needs a licence key. Letta is scored as Letta Code and its App Server, which replaced the original server in 2026.</figcaption>\n</figure>',
  P('<b>Mastra comes closest.</b> It documents a thread shared by several people, messages into an agent that is already running, schedules into a thread, and background subagents that report progress. It does not document a message that only one participant can read, or a way to correct a subagent that is still working.',
    '<b>LangGraph covers a good part of it in its Agent Server.</b> Several assistants can run on one thread, a cron can target a thread, and streams resume. On the open library alone, the server is yours to write.',
    '<b>In the other five, a conversation belongs to one user and starts at one agent.</b> The room that several people share, their roles, the private channels and the relay between agents are application code that you write and run.',
    '<b>What you still write on Arbor.</b> The two web front ends, sign-in for your own users, the tools that reach your billing and case systems, and the prompts. Voice is not available.'),
  '<div>\n' + details + '\n</div>',
  '<p class="note">Sources include: <a href="https://docs.langchain.com/langsmith/auth">LangGraph auth</a> · <a href="https://docs.langchain.com/oss/python/deepagents/async-subagents">LangGraph async subagents</a> · <a href="https://docs.crewai.com/en/concepts/flows">CrewAI Flows</a> · <a href="https://openai.github.io/openai-agents-python/sessions/">OpenAI Agents SDK sessions</a> · <a href="https://learn.microsoft.com/en-us/agent-framework/agents/background-agents">Agent Framework background agents</a> · <a href="https://adk.dev/sessions/session/">ADK sessions</a> · <a href="https://mastra.ai/docs/memory/multi-user-threads">Mastra multi-user threads</a> · <a href="https://mastra.ai/docs/agents/signals">Mastra signals</a> · <a href="https://docs.letta.com/letta-code/app-server">Letta App Server</a></p>')


subagents = S('subagents', 'Agents and subagents exchange messages while both are working',
  P('In several of the frameworks compared here, a subagent is a function call. The parent hands over a task and waits for the result. Some now run subagents in the background and tell the parent when they finish, and Mastra also reports progress. None documents sending a correction to a subagent that is still working.',
    'In Arbor every actor has its own inbox. Starting a subagent is a message, and so is everything after it. The parent ends its turn and is free to answer the user. The subagent can send progress. The parent can send a correction, which the subagent reads at its next step. Agents that are not parent and child can message each other too, when the app allows it.'),
  FP('subagents', figD, 'The same task twice. On the left the user\'s second message waits until the subagent returns. On the right nobody waits: each message starts a short turn for whoever received it. The left panel shows plain call and return. The <a href="#others">comparison of the two apps</a> says which frameworks go further.', LINES_D, 1700),
  SHOT('camp-activity', 2100, 1458, "The Activity tab of the game session: a timeline with one coloured lane per actor. The table's lane runs down the left. A whisper lane starts when a player writes privately. A third lane, old miller, branches off the table's lane where the subagent was started, and a dashed line carries the report back. Each turn row shows its steps and cost.", "The record of that game, one lane per actor. The <code>old_miller</code> lane starts where the table started the subagent, and the dashed line is the report coming back. Every row is a saved step with its cost."),
  P('A message is never dropped in silence. If the subagent has already closed when the correction arrives, the message comes back to the parent marked undeliverable, with the original attached. An actor can send only to addresses it holds: its parent, its children, and any the app has declared it may reach.'))

# ---------- figure: the relay (a lobby, a breakout) ----------
R = []
R += [lbl(16, 24, 'ONE SESSION: TWO CUSTOMERS, ONE EMPLOYEE, TWO AGENTS AND A RELAY', 'start', 't-cap')]
for (nm, role, y) in [('Dan', 'customer', 50), ('Eve', 'customer', 120), ('Jane', 'employee', 190)]:
    R += [box(16, y, 134, 56, nm, role)]
LX = 360
R += [f'<rect class="s-soft" x="{LX}" y="44" width="260" height="210" rx="2"/>', lbl(LX + 14, 66, 'relay: lobby', 'start', 't-b'),
      lbl(LX + 14, 90, 'text: for everyone', 'start', 't-s'), lbl(LX + 14, 108, 'note: for the role employee', 'start', 't-s'),
      lbl(LX + 14, 126, 'whisper: for the one it names', 'start', 't-s'),
      lbl(LX + 14, 154, 'per message: admit, audience,', 'start', 't-s t-m'), lbl(LX + 14, 170, 'present, emit, onMessage', 'start', 't-s t-m'),
      lbl(LX + 14, 198, 'readers: coach   writers: coach', 'start', 't-s'),
      lbl(LX + 14, 226, 'an actor: a ledger, state, an inbox;', 'start', 't-s t-m'), lbl(LX + 14, 242, 'the kernel knows no room', 'start', 't-s t-m')]
R += [box(820, 50, 170, 56, 'coach', 'agent: hears it all'), box(16, 300, 134, 56, 'desk', 'agent: breakouts')]
MID = (150 + LX) / 2
# 1. Dan's text, to everyone
R += [G(1, arr(150, 62, LX - 2, 62), lbl(MID, 56, 'text "my site is down"', 'middle', 't-s'),
        arr(LX, 78, 152, 78), arr(LX, 148, 152, 148), lbl(MID, 142, 'read by everyone', 'middle', 't-s t-m'), arr(LX, 204, 152, 204), lbl(MID, 199, 'text', 'middle', 't-s t-m'),
        arr(620, 62, 818, 62), lbl(719, 56, 'wiretap: every entry', 'middle', 't-s'), badge(LX - 10, 44, 1))]
# 2. the coach's note, to the staff
R += [G(2, arr(818, 92, 620, 92), lbl(719, 86, 'note "offer a credit"', 'middle', 't-s'), lbl(719, 112, 'never hears itself back', 'middle', 't-s t-m'),
        arr(LX, 240, 152, 240), lbl(MID, 235, 'note: Jane alone', 'middle', 't-s t-m'), badge(626, 100, 2))]
# 3. Dan's whisper
R += [G(3, arr(150, 96, LX - 2, 96), lbl(MID, 110, 'whisper { to: Jane }', 'middle', 't-s'),
        arr(LX, 222, 152, 222), lbl(MID, 217, 'whisper', 'middle', 't-s t-m'),
        lbl(719, 140, 'a reader hears whispers too', 'middle', 't-s t-m'), badge(LX - 10, 104, 3))]
# 4. the breakout
R += [f'<rect class="s-soft" x="{LX}" y="300" width="260" height="96" rx="2"/>']
R += [G(4, arr(83, 246, 83, 298), lbl(96, 276, '/breakout', 'start', 't-s'), arr(150, 328, LX - 2, 328), lbl(MID, 322, 'spawns', 'middle', 't-s'),
        lbl(LX + 14, 322, 'relay: breakout', 'start', 't-b'), lbl(LX + 14, 344, 'members: Dan, Jane', 'start', 't-s'),
        lbl(LX + 14, 362, 'audience: the list, one entry each,', 'start', 't-s t-m'), lbl(LX + 14, 380, 'never to its poster; Eve reads none', 'start', 't-s t-m'), badge(LX - 10, 306, 4))]
# 5. the close and its report
R += [G(5, arr(LX, 384, 152, 384), lbl(MID, 378, 'child_report', 'middle', 't-s'), box(660, 300, 330, 56, "the summary, in the desk's state", '{ messages: 6, members: [Dan, Jane] }', 's-commit'),
        arr(620, 348, 658, 348), lbl(825, 378, "the words stay in the session's ledger", 'middle', 't-s t-m'), badge(650, 306, 5))]
figR = svg(1080, 404, "One session with two customers, an employee, two agents and a lobby relay. Dan's text is re-emitted to everyone, including the coach agent that reads the lobby. The coach writes a note into the lobby that only the employee role reads. Dan whispers to Jane; only Jane gets an entry, though the coach hears it too. Jane asks the desk agent for a breakout; the desk spawns a second relay whose audience is the list of its two members. When the desk closes it, the breakout reports a summary.", R)
LINES_R = ["A lobby relay, in five steps.",
  "1. Dan posts a text. The relay re-emits it to everyone: Eve, Jane and the coach, an agent that reads the whole lobby through a wiretap. One outbox entry, its audience the session.",
  "2. The coach decides the staff should offer a credit and sends a note into the lobby. A note is for the employee role, so Jane reads it and the customers never do. The coach never hears its own note back.",
  "3. Dan whispers to Jane. The whisper names its reader in its body, and only Jane gets an entry. The coach hears it anyway: an actor inside the forest hears every entry, whatever its audience.",
  "4. Jane types /breakout. The desk agent spawns a second relay with two members. Its audience hook answers the list, so each message is re-emitted once per member and never to the one who said it. Eve, who reads the session, reads nothing of it.",
  "5. Jane types /done. The desk closes the breakout, which reports a summary as a child report, kept in the desk's state. The words themselves stay in the session's ledger.",
  "Five steps. Every message is a committed step, every reader is decided by the relay, and nothing in the kernel knows what a lobby is."]
RELAY = """
// examples/seed/20-relay/app.ts, trimmed
import { agent, bundle, relay } from '@arbor/sdk';

// hears the whole lobby (a reader); may write a note into it
const coach = agent('coach').wake('chat').hooks({
  beforeTurn: async (ctx) => {
    const heard = ctx.messages
      .filter((m) => m.kind === 'wiretap');
    if (heard.length === 0) return ctx.answer('');
    const line = await ctx.llm.text(coachPrompt(heard));
    if (line.startsWith('NOTE: ')) {
      ctx.send('lobby', 'note', { text: line.slice(6) });
    }
    return ctx.answer(line);
  },
});

// the room: each kind declares its audience
const lobby = relay('lobby', {
  roles: ['customer', 'employee'],
  messages: {
    text: {},                                 // everyone
    note: { for: { role: 'employee' } },      // the staff
    whisper: { for: { participant: 'to' } },  // whom it names
  },
  readers: [coach],
  writers: [coach],
});

// a private room: its members are its audience, as a list
const breakout = relay('breakout', {
  roles: ['customer', 'employee'],
  messages: { text: {} },
  state: { members: [] as string[], said: 0 },
}).hooks({
  boot: (ctx, input) => { ctx.state.members = input.members; },
  admit: (ctx, m) =>
    'participant' in m.from
      && ctx.state.members.includes(m.from.participant)
      ? undefined : false,
  audience: (ctx) =>
    ctx.state.members.map((p) => ({ participant: p })),
  onMessage: (ctx) => { ctx.state.said += 1; },
  summary: (ctx) => ({
    messages: ctx.state.said, members: ctx.state.members,
  }),
});

// the desk opens a breakout on /breakout, closes it on /done
const desk = agent('desk', { instructions: deskPrompt })
  .participants(['customer', 'employee'])
  .subagents(breakout)
  .hooks({
    beforeTurn: (ctx) => {
      const c = command(ctx.messages);
      if (c?.cmd === '/breakout') {
        const child = ctx.spawn('breakout',
          { members: [c.customer, c.by] },
          { name: 'breakout' });
        return ctx.answer('Breakout open: post to ' + child.id);
      }
      if (c?.cmd === '/done') {
        ctx.terminate(ctx.agent.state.breakout);
        return ctx.answer('Closing it.');
      }
    },
    // the breakout's summary arrives as a child_report
    report: (ctx) => { /* keep it in the desk's state */ },
  });

export default bundle({
  app: 'seed-relay',
  roots: [lobby, coach, desk],
  session: {
    roles: {
      customer: { max: 2, principal: true },
      employee: { max: 3 },
    },
    exposed: [lobby, desk],
  },
});
"""
RELAY_PROSE = (
  '<div class="two">\n    <div class="prose">\n'
  "      <p>The wire is plain. A person posts a message whose payload names its kind; an actor sends the kind as the message type. What the relay re-emits is an outbox entry of that kind, carrying who said it and the id and position of the original, so a client can thread on it and drop the echo of its own post. A kind's audience is declared once; a hook decides per message when the declaration is not enough, and a <code>present</code> hook can redact or enrich what goes out.</p>\n"
  "      <p>A relay is an actor to everything else. It has a ledger, state and an inbox; it can be a root or a child; it can refuse a message at the door; a session's close and its archive treat it as any actor. Readers and writers are ordinary bindings, a wiretap and a peer edge, that the bundle adds for you. Nothing was added to the kernel for rooms: the relay is TypeScript over the inbox and the outbox the kernel already has.</p>\n"
  "      <p>Built on 6 November 2026. Seed 20 is the worked example.</p>\n"
  '    </div>\n' + pre(RELAY, 'ts') + '\n  </div>')
relay_sec = S('relay', 'A room: people and agents in one conversation',
  P("Most products need a room at some point: several people and several agents in one conversation, where each message is read by some of them and not the rest. A <b>relay</b> is the second behavior Arbor ships over the actor, beside the agent's loop. It re-emits each message it receives to the audience that message calls for: everyone, one role, one participant, or a list of them. Several people and agents post in; the visibility of each message is the message's own.",
    "Agents join a room as <b>readers</b>, which hear every entry, and <b>writers</b>, whose sends land in it. A member never hears its own words back. A relay that a parent spawns with its members as a list audience is a private breakout; when the parent closes it, the breakout's summary is the parent's report. The figure follows one lobby through a text, a note, a whisper and a breakout."),
  FP('relay', figR, "One lobby relay, a coach that reads it and writes to it, and a breakout the desk opens for two of the four. Each arrow out of a relay is an outbox entry with one audience; a list audience is one entry per member.", LINES_R, 1700),
  RELAY_PROSE)


fork_fig = fig('change', 0)
for _o, _n in [('trial: latest', 'the probe: base r12'), ('trial: new prompt', 'the probe: candidate c1'),
               ('a case: this session, cut at step 7', 'a probe: this session, cut at step 7'),
               ('>judge: 0.62<', '>grade 0.62<'), ('>judge: 0.81<', '>grade 0.81<'), ('then promote', 'then an experiment'),
               ('to make a case. Two trials copy', 'for a probe. Two copies take')]:
    assert _o in fork_fig, _o
    fork_fig = fork_fig.replace(_o, _n)
fork_fig = re.sub(r'<figcaption>.*?</figcaption>', '<figcaption>The first seven steps are copied, never run again, so they cost nothing. The scores are examples. Promoting a candidate stages its overlay as a draft for a person to review, and publishes nothing by itself.</figcaption>', fork_fig, flags=re.S)
fork = S('fork', 'Copying a session at any point to test a change',
  P('Everything an actor does is recorded in order. That record is enough to rebuild the session exactly as it stood after any step, without calling a model again.',
    'So any real conversation can be used as a test. Copy it at the moment things went wrong. Give the copy a different prompt or model. Let it run one more step, or to the end. Then compare the two, step by step, with what each one cost.'),
  fork_fig,
  '''<div class="two">
    <div class="prose">
      <p>For each kind of call, the copy can be told who answers: the live system, the original's recorded answer, a fixed stub, or a generated stand-in. A tool that sent an email in the original does not send it again.</p>
      <p>Grading is the same wherever it happens. An <b>eval</b> is a question you can ask of any ledger: when this happens, was it good? Its matcher finds the moments, its checks and at most one judge score each, and every grade is one number, so grades add up over real sessions and copies alike. A <b>monitor</b> asks evals of live sessions by a policy, sampled after the match so that coverage can be counted. A copy made to ask what-if is a <b>probe</b>; an <b>experiment</b> is the probe made formal: candidates on a base revision, cases gathered by an eval's condition, runs graded by every eval that fires, a held-out share for the verdict, and promote or abandon. A <b>benchmark</b> is a standing set of cases run against each new revision, its score tracked over time. Arbor can also play the part of the user in a copy, to see how a change holds up over a whole conversation.</p>
    </div>
''' + pre(FORK, 'sh') + '''
  </div>''',
  SHOT('compare', 2100, 1458, "Arbor's Compare page for two sessions, A and B, where B is a fork of A at position 56. A table shows each side's revision, steps and spend. A highlighted band names the first difference, and a step-by-step table pairs the two sides and marks whether each step differs in what was consumed, called, sent or the state left.", "A real fork, compared. Session B is a copy of session A taken just before the final answer. The two share everything up to position 56. The table pairs their steps from that point and says what differs in each: the messages consumed, the calls made, the messages sent, or the state left."),
  '<pre class="code out"><b>$ arbor session compare --session 0ee431f0 --with d74eec30</b>\na 0ee431f0: r2, 12 steps, 672 micros\nb d74eec30: r2, 9 steps, 661 micros\nfirst difference: front #0 (a step 2 (epoch 5) at 57, b step 1 (epoch 6) at 211):\n  consumed, calls, sent, state</pre>')

# ---------- figure: quality (evals, monitors, experiments) ----------
Q = []
Q += [lbl(16, 24, 'ONE LIVE SESSION, ITS LEDGER', 'start', 't-cap')]
SX = 16 + 3 * 92
Q += [G(1, f'<rect class="s-held" x="{SX - 6}" y="34" width="{3 * 92}" height="56" rx="3"/>')]
qsteps = [('user', 'refund?'), ('model', 'asks'), ('user', 'order 41'), ('model', 'calls'), ('tool', 'refund'), ('model', 'replies'), ('user', 'thanks'), ('close', '')]
for i, (k, t) in enumerate(qsteps):
    x = 16 + i * 92
    Q += [f'<rect class="s-box" x="{x}" y="40" width="80" height="44" rx="2"/>', lbl(x + 40, 57, k, 'middle', 't-b'), lbl(x + 40, 73, t, 'middle', 't-s t-m')]
Q += [lbl(16, 104, 'every row is a committed step', 'start', 't-s t-m')]
Q += ['<rect class="s-soft" x="16" y="130" width="300" height="118" rx="2"/>', lbl(30, 152, 'eval: refund_handled', 'start', 't-b')]
Q += [lbl(30, 172, 'when: a tool named refund is called', 'start', 't-s'), lbl(30, 190, 'window: the turn that called it', 'start', 't-s'),
      lbl(30, 208, 'check: the reply names the amount', 'start', 't-s'), lbl(30, 226, 'judge: the grader, score "accomplished"', 'start', 't-s'),
      lbl(30, 244, 'grade rule: checks gate, the judge scores', 'start', 't-s t-m')]
Q += [G(1, arr(316, 150, SX - 6, 92, 'ln-flight', 'ah-flight'),
        lbl(366, 122, 'the slice: calls, refund, replies', 'start', 't-s'), badge(SX - 14, 36, 1))]
Q += [G(2, box(360, 130, 250, 60, 'check: amount named', 'passes, costs nothing', 's-cell'),
        box(360, 200, 250, 60, 'judge reads up to the slice', 'accomplished 0.9, sentiment 0.6', 's-cell'),
        arr(610, 160, 652, 160), arr(610, 230, 652, 230),
        box(654, 160, 210, 70, 'grade 0.9', 'one eval, one moment, one number', 's-commit').replace('one eval, one moment, one number', 'one eval, one moment, a number'),
        lbl(759, 250, 'sentiment stays a measure', 'middle', 't-s t-m'), badge(348, 126, 2))]
Q += [lbl(16, 290, 'A MONITOR: WHICH LIVE SESSIONS, AND WHEN', 'start', 't-cap')]
Q += [G(3, '<rect class="s-soft" x="16" y="304" width="300" height="86" rx="2"/>', lbl(30, 326, 'monitor: web-refunds', 'start', 't-b'),
        lbl(30, 346, 'ingress web, one in two, 40 an hour', 'start', 't-s'), lbl(30, 364, 'trigger: on the match', 'start', 't-s'),
        lbl(30, 382, 'matched 3, graded 2, sampled out 1', 'start', 't-s t-m'))]
for j, (t, g, cls) in enumerate([('matched, sampled in', '0.9', 's-commit'), ('matched, sampled out', 'no grade', 's-cell'), ('matched, sampled in', '0.7', 's-commit')]):
    y = 304 + j * 30
    Q += [G(3, f'<rect class="s-box" x="360" y="{y}" width="260" height="22" rx="2"/>', lbl(368, y + 15, f'session {j + 1}: {t}', 'start', 't-s'),
            f'<rect class="{cls}" x="640" y="{y}" width="96" height="22" rx="2"/>', lbl(688, y + 15, g, 'middle', 't-s t-b'))]
Q += [G(3, box(760, 304, 300, 86, 'the matrix cell', 'r12 by refund_handled: mean 0.86, n 41', 's-cell'), lbl(910, 384, 'a mean always with its count', 'middle', 't-s t-m'), badge(348, 300, 3))]
Q += [lbl(16, 428, 'A PROBE: WHAT IF, AT THAT POINT', 'start', 't-cap')]
Q += [G(4, poly([(SX - 6, 92), (SX - 6, 470)], 'ln-flight', 'ah-flight'),
        f'<rect class="s-ghost" x="16" y="442" width="276" height="44" rx="2"/>', lbl(154, 460, 'the first three steps: copied', 'middle', 't-s'), lbl(154, 476, 'never run again, cost nothing', 'middle', 't-s t-m'))]
for i, (k, t) in enumerate([('model', 'calls'), ('tool', 'recorded'), ('model', 'replies')]):
    x = 16 + (3 + i) * 92
    Q += [G(4, f'<rect class="s-box" x="{x}" y="442" width="80" height="44" rx="2"/>', lbl(x + 40, 459, k, 'middle', 't-b'), lbl(x + 40, 475, t, 'middle', 't-s t-m'))]
Q += [G(4, lbl(SX + 132, 504, 'the copy, under candidate c1: a new prompt', 'middle', 't-s'),
        arr(16 + 6 * 92 - 10, 464, 598, 464), box(600, 442, 150, 44, 'grade 0.95', 'the same eval fired', 's-commit'), badge(SX - 14, 438, 4))]
Q += [lbl(16, 536, 'AN EXPERIMENT: THE PROBE MADE FORMAL', 'start', 't-cap')]
gx, gy, cw, rh = 16, 548, 150, 26
cols = ['eval by arm', 'base r12', 'c1 (prompt)', 'c2 (model)']
rows = [('refund_handled', ['0.71, n 12', '0.88, n 12', '0.74, n 12']), ('asks_first', ['0.80, n 12', '0.83, n 12', '0.62, n 12']), ('held out (verdict)', ['0.70, n 4', '0.86, n 4', 'not run'])]
Q += [G(5, *[f'<rect class="s-cell" x="{gx + c * cw}" y="{gy}" width="{cw}" height="{rh}"/>' for c in range(4)], *[lbl(gx + c * cw + cw / 2, gy + 18, t, 'middle', 't-s t-b') for c, t in enumerate(cols)])]
for r, (name, vals) in enumerate(rows):
    y = gy + rh * (r + 1)
    items = [f'<rect class="s-cell" x="{gx}" y="{y}" width="{cw}" height="{rh}"/>', lbl(gx + 8, y + 18, name, 'start', 't-s t-b')]
    for c, v in enumerate(vals):
        cls = 's-commit' if c == 1 else 's-cell'
        items += [f'<rect class="{cls}" x="{gx + (c + 1) * cw}" y="{y}" width="{cw}" height="{rh}"/>', lbl(gx + (c + 1) * cw + cw / 2, y + 18, v, 'middle', 't-s')]
    Q += [G(5 if r < 2 else 6, *items)]
Q += [G(5, lbl(gx, gy + rh * 4 + 20, "cases gathered from real sessions by the eval's condition; every eval that fires grades every replay", 'start', 't-s t-m'), badge(gx - 2, gy - 2, 5))]
Q += [G(6, box(654, gy + 8, 200, 60, 'conclude: promote c1', 'its overlay becomes the draft', 's-commit'), lbl(754, gy + 86, 'the held-out cases were never tuned on', 'middle', 't-s t-m'), badge(646, gy + 4, 6))]
Q += [G(7, lbl(800, 428, 'A BENCHMARK: THE STANDING SET', 'start', 't-cap'), box(800, 442, 264, 44, 'benchmark: refunds', 'run against each new revision', 's-soft'))]
for i, (rv, sc, cls) in enumerate([('r10', '0.78', 's-cell'), ('r11', '0.84', 's-cell'), ('r12', '0.86', 's-commit')]):
    x = 800 + i * 90
    Q += [G(7, f'<rect class="{cls}" x="{x}" y="500" width="84" height="26" rx="2"/>', lbl(x + 42, 518, f'{rv}: {sc}', 'middle', 't-s t-b'))]
Q += [G(7, lbl(800, 544, 'good at 0.85, acceptable at 0.70', 'start', 't-s t-m'), lbl(800, 560, 'a drop is a regression', 'start', 't-s t-m'), badge(788, 438, 7))]
figQ = svg(1080, 700, "One live session's ledger across the top: eight steps. An eval card states a condition (a tool named refund is called), a window (the turn that called it), a check, a judge and a grade rule. Step one highlights the slice the matcher found. Step two shows the check passing, the judge reading the ledger up to the slice and answering named scores, and the grade, one number. Step three shows a monitor's policy, three live sessions of which two are graded and one sampled out, and a matrix cell with a mean and its count. Step four forks a copy at the slice's start under a candidate's prompt, graded by the same eval. Step five shows an experiment's grid of evals by arms with means and counts, step six its held-out row and the promote of the best candidate into the draft, and step seven a benchmark's score per revision against its bands.", Q)
LINES_Q = ["How a session is graded, in seven steps.",
  "1. A session ran. An eval says when it applies: here, when a tool named refund was called. Its matcher reads the ledger and finds the slice, the turn that made the call.",
  "2. The eval's checks are assertions over what the steps committed; they cost nothing. Its judge reads the ledger up to the slice and answers named scores. The grade rule folds them into one number. One eval, one moment, one grade.",
  "3. A monitor decides which live sessions get graded and when. The matcher runs on every session its filter admits; the sample and the hourly ceiling decide at grading time, so matched, graded and sampled out are all counted. The matrix cell is a mean with its count.",
  "4. A probe copies the session at the slice's start under a change, a new prompt here, and lets it run. The same eval fires on the copy and grades it the same way.",
  "5. An experiment is the probe made formal: a base revision, candidates that are immutable overlays on it, cases gathered from real sessions by the eval's condition, and runs that replay every case under every arm.",
  "6. A held-out share of the cases is never tuned on; it is graded once, for the verdict. Concluding promotes the winning candidate's overlay into the app's draft, for a person to publish.",
  "7. A benchmark is a standing set of cases run against each new revision, its score one number against two bands. A drop is a regression.",
  "Every number in this figure is a grade: the same row whether a monitor took it on a live session or a run took it on a copy."]
QUAL = """
# an eval: when the refund tool is called, was the turn good?
arbor quality eval set refund_handled \\
  --matcher '{"when":{"tool_called":{"name":"refund"}}}' \\
  --check '{"slot":"sent","names":"amount"}' \\
  --rubric @rubrics/refund.md --score accomplished

# grade one in two sessions that arrive through the web ingress,
# at most forty an hour, the moment the slice completes
arbor quality monitor set web-refunds --evals refund_handled \\
  --ingress web --sample 0.5 --ceiling 40 --trigger on_match

# the loop: a question, a base, a candidate; run, read, hold out, promote
arbor quality experiment add --question "does a briefer style refund better?" \\
  --base 12 --eval refund_handled --holdout 0.25
arbor quality experiment candidate add x-1 --prompt support=prompts/support-v2.md
arbor quality experiment run x-1
arbor quality experiment report x-1
arbor quality experiment holdout x-1
arbor quality experiment conclude x-1 --promote c1 --note "briefer refunds"

# the standing set, run against every new revision
arbor quality benchmark set refunds --every-revision --good 0.85 --acceptable 0.70
"""
QUAL_PROSE = (
  '<div class="two">\n    <div class="prose">\n'
  "      <p>The pieces sit on the kernel of the next part. A case's prefix is a copy of the ledger up to the slice, stored once by its hash and never run again. A replay is a session of its own kind, kept out of the session list and the stats. A grade is a row. A monitor follows the sessions its filter admits by pinning itself on them, so a session's close and its archive treat the module as any other.</p>\n"
  "      <p>The label is the condition that reaches past the vocabulary: when the kernel cannot see that this became a refund dispute, the app sets a label, and a label set is a position in the ledger like any other. An actor may set a label whose only purpose is to ask for judgement.</p>\n"
  "      <p>Built on 8 and 9 November 2026 from <code>docs/eval-design-v2.md</code>, after a first design that could only grade re-runs was retired. The commands exist today; the console's quality pages are being built against them.</p>\n"
  '    </div>\n' + pre(QUAL, 'sh') + '\n  </div>')
quality = S('quality', 'Grading what happened: evals, monitors and experiments',
  P("An <b>eval</b> is a question you can ask of any ledger: when this happens, was it good? It has a <b>matcher</b>, the condition and the slice it applies to, written over what the ledger records: an actor ran, a tool was called, a message arrived, a cap fired, the session closed, or the app itself set a label. It has <b>judgements</b> of that slice: checks, which are assertions over the four things a step commits and cost nothing, and at most one judge, an agent with a rubric that reads the ledger up to the slice and answers with named scores. And it has a <b>grade rule</b> that folds them into one number between 0 and 1, so grades add up: a mean and a count over any revision, any window of time, any arm of an experiment.",
    "Nothing else judges anything. A <b>monitor</b> says which live sessions get graded and when: a filter, a sample and an hourly ceiling, because judges cost money, and a trigger: on the match, after a delay, when the session goes quiet, or at close. The matcher runs on every session the filter admits and the sample decides at grading time, so what was matched, graded, sampled out and clipped is counted, not guessed. A <b>probe</b> is the copy of the previous section, graded by every eval that fires on it. An <b>experiment</b> is the probe made formal: a question, a base revision, candidates that are immutable overlays on it, cases gathered from real sessions by an eval's condition, runs that replay the cases under the base and the candidates, a held-out share graded once for the verdict, and a conclusion that stages the winning overlay as a draft for a person to publish. A <b>benchmark</b> is a standing set of cases run against each new revision, its score one number tracked over time against two bands."),
  FP('quality', figQ, "Seven steps over one session. The numbers are examples; the shapes are the ones the module writes. A grade carries its eval's version, its slice, its source (a monitor, a run, a probe) and what the judge cost, so every aggregate on this page is a sum over the same row.", LINES_Q, 1700),
  QUAL_PROSE)


shared = S('shared', 'Partitions, shared memory and schedules',
  P('Three things that most agent projects end up building for themselves are part of Arbor.',
    'A <b>partition</b> is a key that groups an app\'s sessions: a customer, a campaign, a tenant. The app chooses whether a partition may have many open sessions, one at a time, or one ever. Memory and documents can be scoped to it.',
    '<b>Memory</b> is one store of notes. Each note has a reach (one session, a partition, the whole app) and an audience (one actor, every actor of one kind, a parent and its children, a named group, or everyone). An agent sees the notes in scope without asking.',
    'A <b>schedule</b> posts a message on a timer, as the app itself, into a partition or the app. Inside a session, an actor sets a timer by sending itself a message with a later delivery time.'),
  F(figE, 'A note written during Monday\'s session is there on Tuesday because it belongs to the partition, not the session. The grid shows why one store is enough: private working memory, a shared tone for one conversation, a game master\'s secrets and a company-wide style guide are the same thing at different scopes.'))

def retitle(i, title, drop_eyebrow=True):
    b = sec(i)
    b = re.sub(r'\s*<p class="eyebrow">.*?</p>', '', b, count=1)
    b = re.sub(r'<h2>.*?</h2>', f'<h2>{title}</h2>', b, count=1, flags=re.S)
    return b + '\n'

actor = retitle('actor', 'What an actor is')
step = retitle('step', 'What a step saves')
step = step.replace('Every guarantee on this page comes from this.', 'The other properties on this page follow from it.')
crash = retitle('crash', 'What happens when a node crashes')
LINES_CRASH = ['A turn, from the first message to the reply.',
  'A message lands in the inbox. The message is a row in the store.',
  'Node A claims the actor. The claim is a lease with an epoch.',
  'Step 1 runs and commits: one write.',
  'Step 2 commits. The result of that model call is now in the ledger.',
  'Step 3 is running. Nothing of step 3 is saved yet.',
  'Node A dies. Step 3 was never committed, so step 3 never happened.',
  'The lease runs out. Node B claims the actor at a new epoch.',
  'Node B runs step 3 from the state step 2 left. Steps 1 and 2 are not repeated.',
  'Step 4 commits and sends the reply.',
  "Node A's crash cost one step. The ledger holds steps 1 to 4, each once."]
crash = crash.replace('<figure>', '<figure data-player>', 1)
crash = re.sub(r'<div class="replay">.*?</div>', lambda m: CONTROLS('crash', LINES_CRASH), crash, count=1, flags=re.S)
assert 'rp-seek' in crash
idle = retitle('idle', 'What runs between messages')
layers = retitle('layers', 'The three layers')
layers = re.sub(r'<pre>.*?</pre>', lambda m: pre(CARE, 'ts'), layers, flags=re.S)
release = S('release', 'Releasing a new version',
  P('A session records the exact version of the app it started on and keeps it until it closes. Publishing a new version never changes a conversation in progress. New sessions find their version on the way in, and an ingress can send a share of them to a new version first.'),
  path_ol)
inside = retitle('inside', 'Traces, the ledger and cost')
inside = inside.replace('<ul class="cells">', SHOT('team-costs', 2100, 846, "The Costs tab of a session. A bar shows 0.0023 dollars spent of a 0.10 dollar budget. A table breaks the spend down by actor: the front agent and three research subagents, each with its own cost, call count and token counts.", "What one real conversation cost, by actor. The front agent started three research subagents, and each one's spend is counted separately and rolled up. The bar is the session's budget.") + '\n' + SHOT('team-diag', 2100, 1035, "The Diagnostics tab of the same session, listing traces. Each row is one turn of one actor, with its start time, duration, number of spans and cost.", "The traces for the same conversation. Each row is one turn of one actor, with its duration and cost. The same data is exported over OpenTelemetry.") + '\n<ul class="cells">', 1)
deploy = retitle('deploy', 'Running it')
lineage = S('lineage', 'Prior art',
  P('Arbor combines four established designs and applies them to work whose latency is dominated by model calls.'),
  cells_lineage.replace('Took: a restart never repeats a finished call. Changed: Arbor rebuilds state by folding the record and never re-runs handler code, so handlers need not be deterministic.', "Took: a restart never repeats a finished call. Changed: an actor's state is saved data, so no code runs to rebuild that state. Only a turn that was cut short is run again."))
compare = S('compare', 'Feature comparison',
  P('This table lists capabilities one by one, including the ones Arbor lacks. Each cell for another project comes from that project\'s own public documentation, read on 5 November 2026, and scores what you can run yourself. A feature that needs the vendor\'s hosted or licensed product is marked paid.'),
  """<ul class="legend" aria-label="Marks used in the table">
    <li><i class="v y"></i>yes</li>
    <li><i class="v p"></i>partial</li>
    <li><i class="v n"></i>no</li>
    <li><i class="tag-h">paid</i>needs the vendor's hosted or licensed product</li>
    <li><i class="tag-u">n/d</i>not documented, which is not the same as no</li>
  </ul>""",
  '<figure>\n<div class="plate mxwrap" tabindex="0" role="region" aria-label="Feature comparison table; scrolls sideways">\n' + TB.table(TB.FEAT, TB.FEAT_NAMES, 'Capability') + '\n</div>\n<figcaption>Coding agents are left out, since they are a different kind of tool. Letta is scored as Letta Code and its App Server. These projects ship weekly, so check a cell before relying on it.</figcaption>\n</figure>',
  P('<b>How to read it.</b> Arbor is strongest in the first group and in operating, and weakest in reach. That is the shape of a young runtime built around one guarantee.',
    '<b>The nearest neighbours.</b> Mastra is the closest on durability. It documents a claim with write fencing in open source, and it has a studio and evals you can host. LangGraph has the most established crash recovery of the seven, with a checkpoint at each super-step and forking from any of them.',
    '<b>The row that differs in kind.</b> No other project documents one transaction for the messages consumed, the new state and the messages sent. Most describe separate or best-effort writes, and several ask you to make tools safe to repeat. That single write is where Arbor\'s exact spend cap comes from, and its guarantee that nothing is handled twice.'),
  '<p class="note">Sources: <a href="https://docs.langchain.com/oss/python/langgraph/checkpointers.md">LangGraph checkpointers</a> · <a href="https://docs.crewai.com/en/concepts/checkpointing">CrewAI checkpointing</a> · <a href="https://openai.github.io/openai-agents-python/human_in_the_loop/">OpenAI Agents SDK, human in the loop</a> · <a href="https://learn.microsoft.com/en-us/agent-framework/workflows/checkpoints">Microsoft Agent Framework checkpoints</a> · <a href="https://adk.dev/sessions/session/rewind/">Google ADK sessions</a> · <a href="https://mastra.ai/docs/long-running-agents/durable-agents.md">Mastra durable agents</a> · <a href="https://mastra.ai/reference/processors/token-cost-control">Mastra cost control</a> · <a href="https://docs.letta.com/letta-code/app-server">Letta App Server</a></p>')
cells_limits = cells_limits.replace('<b class="h">You need A2A, voice, or a sandbox for model-written code</b><span>None is built. Several of the frameworks above have them.</span>', '<b class="h">You need voice, or a general code sandbox</b><span>Voice is not built. A model can write a program over the agent\'s own tools, and a coding workspace gives an agent files and a sandboxed shell with filtered network access on the node\'s own machine, but there is no hosted sandbox for running arbitrary code. Several of the frameworks above have these.</span>')
assert 'general code sandbox' in cells_limits
limits = S('limits', 'Where Arbor is the wrong choice',
  P('Arbor suits conversations that last, cost money at every step, involve several agents or people, and have to be explained afterwards. It is the wrong choice in these cases.'),
  cells_limits)
status_body = status_body.replace('<li>Tools from MCP servers, guardrail rules, approvals, client-side tools.</li>', '<li>Tools from MCP servers, guardrail rules, approvals, client-side tools. Every tool receives its call id as an idempotency key.</li>')
assert 'idempotency key' in status_body
status_body = status_body.replace('The source is private and no license is granted.', 'The source is released under the MIT License.')
assert 'MIT License' in status_body
status_body = status_body.replace('<li>A model-written script that batches several tool calls into one turn.</li>\n', '')
status_body = status_body.replace('Every tool receives its call id as an idempotency key.</li>', 'Every tool receives its call id as an idempotency key.</li>\n        <li>The <code>run</code> tool: a program the model writes, whose every tool call is a saved step.</li>\n        <li>A typed final reply: an agent declares a JSON Schema, and Arbor checks the reply and asks again before anything leaves.</li>\n        <li>An actor can refuse a role\'s messages at the door while the session stays open, and accept them again later.</li>\n        <li>A relay: a shipped actor that re-emits each message to the audience the message calls for, so several people and agents share one record with per-message visibility.</li>\n        <li>One session declaration per app says which roots the outside may reach; an internal actor is unreachable through the API, whatever its id, and the protocol (HTTP or A2A) sits on the ingress.</li>\n        <li>An Agent2Agent (A2A 1.0) agent over JSON-RPC: the app opts in as a composition of two actors, a context agent and a task actor instanced by a key, whose task state the actor declares and the ingress translates; streaming and push notifications included.</li>')
assert 'batches several tool calls' not in status_body and 'program the model writes' in status_body
status = S('status', 'Status', status_body)
tryit = retitle('try', 'Quick start')
tryit = re.sub(r'<pre>.*?</pre>', lambda m: pre(TRY, 'sh'), tryit, flags=re.S)
terms = S('terms', 'Glossary', terms_dl.replace('</dl>', '''<div><dt>partition</dt><dd>A key that groups an app's sessions, such as a customer or a campaign.</dd></div>
    <div><dt>participant</dt><dd>A person or service that has joined a session in a role.</dd></div>
    <div><dt>held call</dt><dd>A tool call that waits for a person or an outside system to answer.</dd></div>
  </dl>'''))
footer = re.search(r'<footer>.*?</footer>', s, re.S).group(0)

NEW = MR.build(dict(box=box, arr=arr, poly=poly, lbl=lbl, svg=svg, F=F, S=S, P=P, SHOT=SHOT, pre=pre, G=G, FP=FP, step_fig=step_fig, client_src=os.path.join(os.path.dirname(os.path.abspath(__file__)), 'clientdemo', 'chat.mjs'), run_prog=os.path.join(os.path.dirname(os.path.abspath(__file__)), 'run', 'program.js'), router_src=os.path.join(os.path.dirname(os.path.abspath(__file__)), '..', '..', '..', 'examples', 'seed', '17-router', 'app.ts')))
idle = NEW['idle']
step = NEW['step']
inside = re.sub(r'<figure>.*?</figure>', lambda m: NEW['trace_fig'], inside, count=1, flags=re.S)
how_intro = '''<section id="how">
  <h2>How Arbor saves its work</h2>
  <div class="prose">
    <p>Everything above rests on a small core. Arbor is a durable runtime for trees of actors. An actor moves forward only in steps, and each step is saved in a single write before the next begins. The sections below show that rule and what follows from it.</p>
  </div>
  ''' + legend + '''
</section>
'''

# ---------- figure: Agent2Agent (the client, the edge, the composition) ----------
T = []
T += [lbl(16, 24, 'AN A2A CLIENT, THE EDGE, AND THE COMPOSITION INSIDE THE SESSION', 'start', 't-cap')]
T += [box(16, 56, 150, 284, 'A2A client', 'any agent, any SDK')]
T += ['<rect class="s-ghost" x="210" y="44" width="220" height="400" rx="2"/>', lbl(224, 64, 'INGRESS agents, KIND a2a', 'start', 't-cap'),
      box(226, 80, 188, 44, 'agent-card.json', 'derived, never written'),
      box(226, 148, 188, 44, 'JSON-RPC 2.0', 'SendMessage, GetTask, ...'),
      box(226, 220, 188, 44, 'SSE', 'the task stream, translated'),
      box(226, 290, 188, 44, 'push', 'by the outbound module')]
T += ['<rect class="s-soft" x="470" y="44" width="594" height="400" rx="2"/>', lbl(484, 64, 'ONE SESSION, ONE contextId', 'start', 't-cap'),
      box(484, 80, 230, 56, 'concierge', 'context root, a singleton'),
      box(770, 80, 280, 56, 'trip, instance 1: the taskId', 'task root, one actor per task')]
T += [lbl(484, 150, "the task's state: declared by the actor, moved only by its calls", 'start', 't-s t-m')]
pills = [('submitted', 's-box'), ('working', 's-box'), ('input-required', 's-held'), ('working', 's-box'), ('completed', 's-commit')]
PX = [484, 600, 716, 832, 948]
for i, ((t, cls), x) in enumerate(zip(pills, PX)):
    f = 2 if i < 2 else 3 if i == 2 else 4
    items = [f'<rect class="{cls}" x="{x}" y="156" width="104" height="28" rx="14"/>', lbl(x + 52, 174, t, 'middle', 't-s t-b')]
    if i > 0:
        items.append(arr(x - 12, 170, x - 2, 170))
    T += [G(f, *items)]
# 1. the card
T += [G(1, arr(166, 102, 224, 102), lbl(195, 96, 'GET', 'middle', 't-s'), badge(218, 84, 1))]
# 2. the first message
T += [G(2, arr(166, 170, 224, 170), lbl(195, 164, 'send', 'middle', 't-s'), arr(414, 170, 482, 170), lbl(448, 164, 'post', 'middle', 't-s'),
        arr(768, 108, 716, 108), lbl(742, 76, 'task_event', 'middle', 't-s t-m'), badge(218, 152, 2))]
# 3. a question
T += [G(3, lbl(768, 212, 'needInput("which date?")', 'middle', 't-s t-m'), badge(708, 152, 3))]
# 4. the answer and the artifact
T += [G(4, lbl(990, 212, 'complete([itinerary])', 'middle', 't-s t-m'), box(770, 236, 280, 44, 'artifact: itinerary-1', 'of the artifacts module', 's-commit'),
        lbl(484, 262, 'a message by taskId: a post to the instance', 'start', 't-s t-m'), badge(940, 152, 4))]
# 5. stream and push
T += [G(5, arr(482, 242, 414, 242), lbl(484, 232, 'the stream: a2a.status and a2a.artifact entries', 'start', 't-s t-m'),
        arr(482, 312, 414, 312), lbl(484, 334, 'a push config: an outbound target', 'start', 't-s t-m'),
        arr(224, 242, 166, 242), arr(224, 312, 166, 312), badge(218, 224, 5))]
# 6. a second task, listed and cancelled
T += [G(6, box(770, 300, 280, 44, 'trip, instance 2', 'a second task in the context', 's-ghost'),
        lbl(910, 366, 'ListTasks lists them; CancelTask: canceled', 'middle', 't-s t-m'), badge(760, 296, 6))]
# 7. the admission
T += [G(7, box(226, 384, 188, 44, 'the admission', 'no composition: refused'), lbl(484, 424, 'nothing in the kernel, the runtime or the loop knows the protocol exists', 'start', 't-s t-m'), badge(218, 388, 7))]
figT = svg(1080, 460, "An A2A client on the left, the edge in the middle (the card, the JSON-RPC operations, the SSE stream, push) and one session on the right holding the composition: a context root and a task root instanced per task. The task's state moves through submitted, working, input-required, working and completed by the actor's own calls. A second task in the same context is listed and cancelled. An ingress of kind a2a refuses an app without the composition.", T)
LINES_T = ["An Agent2Agent agent, in seven steps.",
  "1. A client fetches the card. It is derived, never written: the name and description from the actor's describe, the skills from the task root and the subagents it can spawn, the version from the release the ingress routes to, the security scheme from the ingress.",
  "2. The client sends a message with no ids. The edge opens a session, which is the contextId, boots the context agent, opens one instance of the task root keyed by the edge, which is the taskId, and posts the message to it. The task boots as submitted and moves to working on its first step. The context agent hears each transition as a task_event over a peer edge.",
  "3. The task actor asks a question with ctx.task.needInput. The state moves to input-required, by the actor's call and nothing else. The answer to the client's SendMessage is this task, read from the actor's projection.",
  "4. The client answers by taskId. The post goes straight to the task instance, which moves to working, writes an itinerary through the artifacts module and completes. The protocol's artifact is a real artifact a participant can read through the artifacts routes. The actor ends.",
  "5. Every transition and every artifact is an entry on the task's outbox stream. SendStreamingMessage and SubscribeToTask read that stream over SSE until a terminal state; a push notification config becomes an outbound target the outbound module delivers, one POST per entry, at least once.",
  "6. A second message in the same context opens a second task. ListTasks lists the context's tasks newest first; CancelTask posts a cancel event the actor honours or refuses; a request the actor rejects in its first step reads rejected.",
  "7. Binding an ingress of kind a2a to an app without the composition is refused at the write, not warned about. Nothing in the kernel, the runtime or the loop knows the protocol exists: the composition is two roots built from Arbor's own blocks, and the edge is a translation.",
  "Seven steps. The protocol's state machine lives in the actor, where the implementer can see it; the edge translates and the kernel stays protocol-agnostic."]
A2A = """
// examples/seed/21-a2a/app.ts, trimmed
import { a2a, actor, bundle, isMessage } from '@arbor/sdk';

// the context agent: one per conversation, on the card
const concierge = actor('concierge', { state: { tasks: {} } })
  .participants(['customer'])
  .describe({
    summary: 'Trip concierge',
    description: 'Where to, one question, an itinerary back.',
    tags: ['travel', 'booking'],
    examples: ['Book me a trip to Lisbon'],
  })
  .receive((ctx, batch) => {
    for (const m of batch) {
      // a task_event: one of a task's transitions
      if (m.type !== 'task_event') continue;
      ctx.state.tasks[m.body.task] = m.body.state;
    }
  });

// the task actor: one instance per task; it owns the lifecycle
const trip = actor('trip', { state: { request: '' } })
  .artifacts(['itinerary'], { write: ['itinerary'] })
  .a2aTask({ onCancel: () => true })
  .receive(async (ctx, batch) => {
    for (const m of batch) {
      if (!isMessage(m, 'user_msg')) continue;
      if (ctx.task.state !== 'working') continue;
      if (ctx.state.request === '') {
        if (m.body.text.includes('moon')) {
          ctx.task.reject('I do not book that.');
          return;
        }
        ctx.state.request = m.body.text;
        ctx.task.needInput('Which date do you travel?');
        continue;
      }
      await ctx.task.complete([{
        kind: 'itinerary',
        name: 'itinerary-' + ctx.self,
        content: '# Itinerary\\n\\n' + ctx.state.request
          + ', on ' + m.body.text,
      }]);
    }
  });

// the builder wires the two: a singleton, a keyed instance,
// a peer edge between them, the annotations the edge reads
const desk = a2a({ context: concierge, task: trip });

export default bundle({
  app: 'travel',
  roots: [...desk.roots],
  session: {
    roles: {
      customer: {
        max: 1, principal: true, may: ['artifacts.read'],
      },
    },
    exposed: [...desk.exposed],
  },
  uses: { artifacts: { kinds: {
    itinerary: { mime: 'text/markdown' },
  } } },
});
"""
A2A_SH = """
# an ingress of kind a2a over the latest revision;
# refused when the app has no composition
arbor ingress set agents --label latest --kind a2a \\
  --env prod

# what a client reads, and where it talks
curl -H "Authorization: Bearer $TOKEN" \\
  https://node.example/v1/apps/travel/ingress/agents\\
  /roots/concierge/agent-card.json
# the operations: POST .../roots/concierge/a2a
# JSON-RPC 2.0, header A2A-Version: 1.0
"""
A2A_PROSE = (
  '<div class="two">\n    <div class="prose">\n'
  "      <p>An agent that wants A2A is <b>A2A inside</b>. The protocol is a message format and a state machine, and its states, working, input-required, completed, failed, canceled, are states of an actor, not facts a reader can infer from a ledger: an idle actor is not asking for input, and a session that ends by its lifetime did not fail. Two drafts that tried to put the protocol on an app transparently both broke. So the implementer opts in, openly, with a composition of two roots built from Arbor's own blocks: a <b>context</b> root, a singleton that is the conversation and the agent the card describes, and a <b>task</b> root instanced per task, whose state moves only through its own calls and whose every transition is an entry on its stream.</p>\n"
  "      <p>The edge translates. A protocol is an ingress kind, the same binding that routes a label or a split; the <code>a2a</code> kind reads the card from <code>describe</code> and a few namespaced annotations, maps the operations onto an open, a post, a held call and a stream, and refuses an app that lacks the composition. For an agent whose receive is the model loop, the behavior decides what a final reply means: it completes the task, asks a question, or hands the model two tools to choose. A held client call aimed at the caller is input-required while it waits.</p>\n"
  "      <p>Built on 7 and 8 November 2026 from <code>docs/a2a-design.md</code> and checked live with the reference Python SDK: nineteen of nineteen operations, from the card through push to cancel. The other direction, Arbor calling a remote A2A agent as a tool, is not built; neither are the HTTP+JSON and gRPC bindings or a public, tokenless agent.</p>\n"
  '    </div>\n<div style="display:grid;gap:16px">' + pre(A2A, 'ts') + pre(A2A_SH, 'sh') + '</div>\n  </div>')
a2a_sec = S('a2a', 'Serving an Agent2Agent agent',
  P("Agent2Agent (A2A) is the Linux Foundation protocol by which one agent calls another: a card that says what an agent does, messages that open tasks, tasks that move through a small set of states, artifacts that come back, and streams and webhooks that follow a task as it works. Arbor serves an A2A agent at its edge, as an ingress of kind <code>a2a</code> over an app that has opted into the protocol's task lifecycle.",
    "The figure follows one client through the card, a first message, a question and its answer, the stream, a second task and the one thing the edge refuses."),
  FP('a2a', figT, "The client on the left, the edge in the middle, one session on the right. The contextId is the session; the taskId is the actor id of one instance of the task root. The task's states are the actor's own, shown in its projection and moved only by its calls.", LINES_T, 1900),
  A2A_PROSE)

PARTS = [
 ('What you can build', [('support', 'A support conversation'), ('rpg', 'A tabletop game'), ('subagents', 'Messaging with subagents'), ('relay', 'A room: people and agents'), ('actors', 'Plain actors'), ('run', 'Programs that call tools'), ('fork', 'Copying a session'), ('quality', 'Grading what happened'), ('shared', 'Partitions, memory, schedules')]),
 ('How Arbor works', [('how', 'How Arbor saves its work'), ('actor', 'What an actor is'), ('step', 'What a step saves'), ('crash', 'When a node crashes'), ('idle', 'Between messages'), ('streaming', 'Streaming'), ('postgres', 'Postgres and scale'), ('placement', 'Where a tenant lives'), ('layers', 'The three layers'), ('release', 'Releasing a version')]),
 ('Building and operating', [('integrate', 'Connecting your app'), ('a2a', 'Serving an A2A agent'), ('agents', 'Operated by a coding agent'), ('inside', 'Traces, ledger and cost'), ('deploy', 'Running Arbor'), ('try', 'Quick start')]),
 ('How Arbor compares', [('others', 'The two apps elsewhere'), ('compare', 'Feature comparison'), ('temporal', 'Temporal'), ('lineage', 'Prior art'), ('limits', 'Where Arbor is the wrong choice')]),
 ('Reference', [('status', 'Status'), ('terms', 'Glossary')]),
]
SEC = dict(support=support, rpg=rpg, subagents=subagents, relay=relay_sec, a2a=a2a_sec, actors=NEW['actors'], run=NEW['run'], fork=fork, quality=quality, shared=shared, how=how_intro, actor=actor, step=step, crash=crash, idle=idle,
           streaming=NEW['streaming'], postgres=NEW['postgres'], placement=NEW['placement'], layers=layers, release=release, integrate=NEW['integrate'], agents=NEW['agents'], inside=inside, deploy=deploy, **{'try': tryit},
           others=others, compare=compare, temporal=NEW['temporal'], lineage=lineage, limits=limits, status=status, terms=terms)
head = head.replace('dl.terms {', MR.NAV_CSS.lstrip('\n') + 'dl.terms {', 1)
body = header
for n, (title, secs) in enumerate(PARTS):
    body += f'\n<p class="part">Part {["one","two","three","four","five"][n]}: {title[0].lower() + title[1:]}</p>\n\n' + ''.join(SEC[i] for i, _ in secs)
page = head + '<div class="layout">\n' + MR.nav(PARTS) + '\n<div class="page">\n\n' + body + footer + '\n\n</div>\n</div>\n\n' + '<script>' + MR.NAV_JS + '</script>\n'
page, missed = WD.apply(page)
open(OUT, 'w').write(page)
print('wording misses:', missed)
print(len(page), page.count('<section'), page.count('<figure>'))
