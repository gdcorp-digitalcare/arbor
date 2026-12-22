#!/usr/bin/env python3
"""A prototype of the session's story: the raw ledger read told by task.

Reads the node's raw ledger (GET /v1/apps/{app}/sessions/{id}/ledger) and prints what a
person would want to know: who asked what, what each actor did about it, what
it waited on, how it ended, what it cost. Nothing here is served by the node
yet: this is the shape the story view would serve, derived the slow way, so
the shape can be judged before it is built.

usage: story.py <ledger.json> [--raw]
"""
import json, sys, re
from datetime import datetime

W = 96


def ts(s):
    return datetime.fromisoformat(s.replace('Z', '+00:00'))


def clock(s):
    return ts(s).strftime('%H:%M:%S')


def dur(a, b):
    d = (ts(b) - ts(a)).total_seconds()
    if d < 1:
        return f'{d*1000:.0f}ms'
    if d < 60:
        return f'{d:.1f}s'
    return f'{int(d//60)}m{int(d%60):02d}s'


def money(micros):
    return f'${micros/1e6:.4f}' if micros else '$0'


def short(text, n=110):
    text = re.sub(r'\s+', ' ', str(text)).strip()
    return text if len(text) <= n else text[:n - 1] + '…'


def quote(text, n=110):
    return '“' + short(text, n) + '”'


class Story:
    def __init__(self, d):
        self.d = d
        self.agents = {a['id']: a for a in d['agents']}
        self.names = {a['id']: a.get('name') or a['id'][-6:] for a in d['agents']}
        self.kind = {}
        for a in d['agents']:
            urn = a.get('definition_urn', '')
            self.kind[a['id']] = 'workspace' if ':workspace:' in urn else 'agent'
        self.parent = {}
        self.results = {}    # call id -> (output text, at)
        self.answered = {}   # call id -> note body (who answered)
        self.approval = {}   # call id -> {prompt, by, at_req, at_ok}
        self.facts = {}      # call id -> coding fact payloads from the callee
        self.crashes = {}    # agent -> its turn_crashed events, in order
        self.index()

    def name(self, aid):
        return self.names.get(aid, 'someone')

    def index(self):
        """One pass in commit order: steps with what each consumed."""
        pending = {}        # agent -> processed rows waiting for its step
        self.turns = {}     # (agent, epoch) -> {steps: [...], first_at, last_at}
        self.order = []
        last_step = {}
        for e in self.d['entries']:
            k, kind = e['entry'], e.get('kind')
            if k == 'event' and kind == 'spawn':
                self.parent[e['payload']['child']] = e.get('from_agent')
            if k == 'event' and kind == 'turn_crashed':
                self.crashes.setdefault(e.get('from_agent'), []).append(e)
            if k == 'processed':
                pending.setdefault(e.get('to_agent'), []).append(e)
            elif k == 'step':
                st = e['step']
                key = (st['agent_id'], st['epoch'])
                t = self.turns.get(key)
                if t is None:
                    t = self.turns[key] = {'agent': st['agent_id'], 'epoch': st['epoch'], 'steps': [], 'at': e['at'], 'out': []}
                    self.order.append(key)
                rec = {'pos': e['pos'], 'at': e['at'], 'step': st, 'consumed': pending.pop(st['agent_id'], []), 'out': []}
                t['steps'].append(rec)
                t['end'] = e['at']
                last_step[st['agent_id']] = rec
                for it in st.get('entries') or []:
                    if it.get('type') == 'function_call_result':
                        self.results[it['callId']] = (it.get('output'), e['at'])
                for n in st.get('notes') or []:
                    b = n.get('body')
                    if n['type'] == 'loop.call_answered':
                        self.answered[b['call_id']] = dict(b, at=e['at'])
                    if n['type'] == 'loop.approval_requested':
                        self.approval.setdefault(b['call_id'], {}).update(prompt=b.get('prompt'), at_req=e['at'])
                    if n['type'] == 'loop.approval_granted':
                        self.approval.setdefault(b['call_id'], {}).update(by=b.get('by'), at_ok=e['at'])
            elif k == 'outbox':
                rec = last_step.get(e.get('from_agent'))
                if rec is not None:
                    rec['out'].append(e)

    # ---- grouping epochs into tasks: what a person calls "it handled my message"
    def tasks(self):
        cur = {}
        out = []
        for key in self.order:
            t = self.turns[key]
            first = next((c for s in t['steps'] for c in s['consumed']), None)
            cont = (first is None and t['agent'] in cur) or (first is not None and first['kind'] in ('client_event', 'wake', 'child_report', 'child_event'))
            if cont and t['agent'] in cur:
                cur[t['agent']]['turns'].append(t)
            else:
                task = {'agent': t['agent'], 'turns': [t], 'cause': first}
                cur[t['agent']] = task
                out.append(task)
        return out

    # ---- one tool call, told in a line or two
    def call_lines(self, it, at):
        name, cid = it['name'], it['callId']
        try:
            args = json.loads(it.get('arguments') or '{}')
        except ValueError:
            args = {}
        out, rat = self.results.get(cid, (None, None))
        took = f' · {dur(at, rat)}' if rat else ''
        res = None
        if out is not None:
            try:
                res = json.loads(out)
            except (ValueError, TypeError):
                res = out
        lines = []
        ap = self.approval.get(cid)
        if name.startswith('ws_'):
            op = name[3:]
            ws = args.get('workspace') or 'workspace'
            head = f'{ws} ▸ {op}'
            r = res if isinstance(res, dict) else {}
            if op == 'shell':
                bg = ' (background)' if args.get('background') else ''
                head += f' `{short(args.get("command"), 70)}`{bg}'
                if 'exit' in r:
                    head += f' → exit {r["exit"]}'
                if r.get('process'):
                    head += f' → process {r["process"]}'
                lines.append(head + took)
                tail = (r.get('output') or r.get('tail') or '').strip().splitlines()
                for l in tail[:3]:
                    lines.append('      ' + short(l, 100))
                if len(tail) > 3:
                    lines.append(f'      … {len(tail)-3} more lines')
                return lines
            if op in ('read', 'outline'):
                head += f' {args.get("path", ".")}'
                if isinstance(r, dict) and r.get('lines'):
                    head += f' ({r["lines"]} lines)'
            elif op in ('edit', 'write', 'patch'):
                head += f' {args.get("path", "")}'.rstrip()
                if isinstance(r, dict):
                    d = r.get('diff') or ''
                    add = sum(1 for l in d.splitlines() if l.startswith('+') and not l.startswith('+++'))
                    rem = sum(1 for l in d.splitlines() if l.startswith('-') and not l.startswith('---'))
                    if add or rem:
                        head += f' (+{add} −{rem})'
            elif op == 'grep':
                head += f' {quote(args.get("pattern"), 40)}'
                if isinstance(r, dict) and 'matches' in r:
                    m = r['matches']
                    head += f' → {len(m) if isinstance(m, list) else m} matches'
            elif op == 'commit':
                head += f' {quote(args.get("message", ""), 60)}'
                if isinstance(r, dict) and r.get('head'):
                    head += f' → {str(r["head"])[:8]}'
            elif op == 'push':
                if isinstance(r, dict) and r.get('branch'):
                    head += f' → {r["branch"]}'
            elif op == 'process':
                head += f' {args.get("action", "")} {args.get("id", "")}'.rstrip()
                if args.get('until'):
                    head += f' until {args["until"]}'
                if isinstance(r, dict):
                    for k in ('port', 'state', 'exit'):
                        if k in r:
                            head += f' → {k} {r[k]}'
            if ap:
                lines.append(f'⏸ asked a person: {ap.get("prompt")}')
                if ap.get('by'):
                    lines.append(f'  approved by {ap["by"]} after {dur(ap["at_req"], ap["at_ok"])}')
                else:
                    lines.append('  still waiting')
            if isinstance(r, dict) and r.get('error'):
                head += f' ✗ {short(r["error"], 70)}'
            elif out is None:
                head += ' … no answer yet'
            lines.append(head + took)
            return lines
        if name == 'spawn':
            child = res.get('name') if isinstance(res, dict) else args.get('name')
            return [f'started {child} ({args.get("template")}, task {quote(args.get("task", ""), 40)})']
        if name == 'join':
            return [f'waited for its children to report (join){took}']
        head = f'called {name}({short(json.dumps(args), 60)})'
        if out is not None:
            head += f' → {short(out, 60)}'
        return [head + took]

    def cause(self, c):
        if c is None:
            return 'started with the session'
        p = c.get('payload') or {}
        k = c['kind']
        who = self.name(c['from_agent']) if c.get('from_agent') else None
        if k == 'user_msg':
            sp = (c.get('speaker') or {})
            return f'{sp.get("role") or "a person"} said {quote(p.get("text", ""), 150)}'
        if k == 'boot':
            return f'started by {who}' + (f' with task {quote(p.get("task"), 40)}' if p.get('task') else '')
        if k == 'wake':
            return short(p.get('text') or p.get('kind') or 'a timer', 120)
        return f'{who or "someone"} sent {k}' + (f': {quote(p.get("text"), 80)}' if isinstance(p, dict) and p.get('text') else '')

    def render(self):
        s = self.d['session']
        lines = []
        roster = ', '.join(f'{self.name(a)} ({self.kind[a]}' + (f' of {self.name(self.parent[a])})' if a in self.parent else ')') for a in self.agents)
        lines.append(f'SESSION {s.get("id", "")}   app {s.get("app", "")}   {s.get("status", "")}')
        lines.append(f'actors: {roster}')
        n = {}
        tasks = self.tasks()
        crash_until = {}
        for task in reversed(tasks):
            task['until'] = crash_until.get(task['agent'])
            crash_until[task['agent']] = task['turns'][0]['at']
        for task in tasks:
            crash_until = {task['agent']: task['until']}
            a = task['agent']
            if self.kind[a] == 'workspace':
                continue   # told inline, under the call that asked it
            turns = task['turns']
            steps = [st for t in turns for st in t['steps']]
            if not any(st['step'].get('entries') or st['out'] for st in steps):
                continue
            cost, tokens = 0, 0
            body, final, crashed = [], None, None
            joined = None
            stale = 0
            for ti, t in enumerate(turns):
                first = next((c for st in t['steps'] for c in st['consumed']), None)
                if ti > 0 and first is not None:
                    p = first.get('payload') or {}
                    if first['kind'] == 'wake' and p.get('kind') == 'join-timeout':
                        kids = ', '.join(self.name(x) for x in p.get('children', []))
                        body.append(f'  ✗ gave up after {dur(joined or t["at"], t["at"])}: {kids} never reported')
                    elif first['kind'] != 'client_event':
                        idle = not any(st['step'].get('entries') or st['out'] for st in t['steps'])
                        if idle and first['kind'] == 'wake':
                            stale += 1
                            continue
                        body.append(f'↻ {clock(t["at"])} woken again: {self.cause(first)}')
                for st in t['steps']:
                    for it in st['step'].get('entries') or []:
                        ar = it.get('arbor') or {}
                        if it.get('type') == 'message' and it.get('role') == 'assistant':
                            cost += ((ar.get('cost') or {}).get('total_micros') or 0)
                            u = ar.get('usage') or {}
                            tokens += (u.get('input') or 0) + (u.get('output') or 0)
                            text = ' '.join(c.get('text', '') for c in it.get('content') or [] if c.get('type') == 'output_text')
                            last_text = text
                            calls = any(x.get('type') == 'function_call' for x in st['step'].get('entries') or [])
                            if text.strip() and calls:
                                body.append(f'said {quote(text, 130)}')
                        if it.get('type') == 'function_call':
                            if it['name'] == 'join':
                                joined = st['at']
                                body.append('waited for what it started to report back (join)')
                            else:
                                body.extend(self.call_lines(it, st['at']))
                    for o in st['out']:
                        p = o.get('payload') or {}
                        if o['kind'] == 'reply' and not p.get('interim'):
                            body.append('')
                            body.append(f'◂ {clock(o["at"])} replied {quote(p.get("text", ""), 260)}')
                            final = p.get('text', '')
                        if o['kind'] == 'error':
                            crashed = p.get('error')
            start, end = turns[0]['at'], turns[-1].get('end', turns[-1]['at'])
            mine = [c for c in self.crashes.get(a, []) if start <= c['at'] <= (crash_until.get(a) or '9')]
            for i, c in enumerate(mine):
                body.append(f'✗ {clock(c["at"])} the turn crashed (attempt {i+1}): {short((c["payload"] or {}).get("error", ""), 150)}')
            if not body and not crashed:
                continue
            n[a] = n.get(a, 0) + 1
            start, end = turns[0]['at'], turns[-1].get('end', turns[-1]['at'])
            outcome = 'failed' if crashed else ('replied' if final is not None else 'waiting')
            lines.append('')
            lines.append('─' * W)
            lines.append(f'{self.name(a)} · task {n[a]} · {clock(start)} · {dur(start, end)} · {len(steps)} steps in {len(turns)} turns · {money(cost)} · {outcome}')
            lines.append(f'  ▸ {self.cause(task["cause"])}')
            lines.append('')
            for b in body:
                lines.append('    ' + b)
            if stale:
                lines.append('')
                lines.append(f'    ({stale} timers fired later for calls already answered; each took an empty step)')
            if crashed:
                lines.append('')
                lines.append('  ✗ ' + short(crashed, 200))
        lines.append('')
        return '\n'.join(lines)


if __name__ == '__main__':
    d = json.load(open(sys.argv[1]))
    print(Story(d).render())
