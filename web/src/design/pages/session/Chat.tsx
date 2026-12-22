/*
 * A session's Chat (docs/2026-11-07-design-console-pages.md §3.8.6): Converse, as a board of
 * tiles. Question: what is being said in this session, with whom, and what do
 * I want to say? It reads one view, view/chat (docs/2026-11-08-design-console-views.md §5; its
 * type in data/chatViews.ts), from the current source.
 *
 *   head        tier 1. The session's (SessionHead.tsx): the eyebrow
 *               `Session · Chat`, the name, the facts, the labels; the action
 *               bar the page's one board verb, *Add a tile*; the page's plate.
 *   tally       a quiet line under the head: who is in (n participants, k
 *               active), and on a development node that a tile joins as a role.
 *   board       the dominant: tiles in a grid, two across where the page has
 *               the room, one under it; the default board one conversation
 *               tile per exposed root. The tile set is the URL's
 *               (?tiles=root:front,actor:triage), so a layout is a link (the
 *               card's saved views, later). After the tiles, an empty slot that
 *               adds one.
 *   a tile      its head: the actor's kind mark and name, the tile's kind in
 *               words, the participants in it as avatars with presence (a
 *               conversation tile's), and its own controls (move earlier, move
 *               later, remove). Its transcript in its own scroll box, opened at
 *               the end and following new items; scrolled up, new items raise
 *               a pill instead. A conversation tile: the participants'
 *               messages (avatar, name, role, time, the text, attachments
 *               inline) and the root's replies (its kind mark), the root's
 *               calls, a held call in its tree, a refusal at its door and the
 *               joins as quiet lines; each with its step, to the Ledger. Its
 *               foot the composer, posting as whoever the console is (the
 *               operator, or the identity it acts as: console/identity.ts),
 *               the door's refusal said before anyone types. On a development
 *               node it leads with *Join as* each role the session has: the
 *               node mints that role's identity, the console acts as it (the
 *               bar says so, with the way back) and it joins the session in
 *               the role. Outside dev mode whoever the console is posts where
 *               a role admits them, else the foot says who may post and that
 *               they watch. An
 *               actor tile: its inbox and its outbox in two columns (one, an
 *               inbox or outbox tile), each message its sender or addressee,
 *               its kind and its text or payload in a line.
 *   peek        ?peek=add: the add drawer (a root, or an actor and which side); ?peek=item:<id>: an item's drawer (who,
 *               to whom, when, the step, the payload as read-only JSON).
 *
 * Verbs (the card's): Post from a conversation tile (`roots.post` through
 * @arbor/client's session.send, data/sessionWrites.ts; the node's reason when
 * it refuses); Join as a role, on a development node; add, remove and arrange
 * tiles. Two people on one root are two turns of Join as, one at a time: the
 * console is one identity at once, and the bar always says which.
 *
 * Responsive (a container query on the page's root): two tiles across over
 * 900, one under; at 390 the tile's head wraps, the composer's choice above
 * its box, the actor tile's columns one over the other.
 */
import { useLayoutEffect, useRef, useState, type FormEvent, type ReactNode } from 'react';
import {
  ActionBar, ActorName, Avatar, Button, Bytes, Drawer, DrawerBody, DrawerDocument, DrawerFact, DrawerFacts, DrawerFoot, DrawerHead, DrawerSection, DrawerTabs, Icon, IconButton, KindMark, Label, Segmented, Status, Tag, Text, TextInput, Time,
  type TextTone,
} from '../..';
import { Alert, ArrowDown, Attachment, Called, ChevronLeft, ChevronRight, Held, Joined, Left, Plus, Refused, Send, X } from '../../icons';
import type { IconGlyph } from '../../icons';
import { useQueryState } from '../../console/query';
import { chatLoaders } from '../../data/chat';
import { useView } from '../../data/useView';
import type { ChatIdentity, ChatItem, ChatParticipant, ChatRole, ChatRoot, SessionChatView } from '../../data/chatViews';
import { href, routes } from '../../console/paths';
import { ViewFailed, ViewLoading } from '../../console/ViewState';
import { SessionHead } from './SessionHead';
import { isQuiet, joinAudience, parseTiles, payloadLine, quietWords, serializeTiles, tileWords, tokenOf, type Tile } from './ChatWords';
import { ConnectVerbs } from './Connect';
import { useSessionWrites, useWrite } from '../../data/sessionWrites';
import { ActAsButton } from '../../console/ActAs';
import { nameOf, useMe } from '../../console/identity';
import s from './Chat.module.css';

export function Chat({ app, id }: { app: string; id: string }) {
  const q = useView(['session.chat', app, id], chatLoaders(app, id));
  if (q.isPending) return <ViewLoading what="the session's conversations" />;
  if (q.isError) return <ViewFailed what="The session's conversations" error={q.error} source={q.source} />;
  return <ChatBody view={q.data} />;
}

const PEEK = 'peek';
const PEEK_ADD = 'add';
const PEEK_ITEM = 'item:';

export function ChatBody({ view }: { view: SessionChatView }) {
  const q = useQueryState();
  const tiles = parseTiles(q.get('tiles'), view);
  const setTiles = (next: Tile[]) => q.set({ tiles: serializeTiles(next, view) }, { replace: true });
  const peek = q.get(PEEK);
  const peekedId = peek?.startsWith(PEEK_ITEM) ? peek.slice(PEEK_ITEM.length) : undefined;
  const peeked = peekedId !== undefined ? findItem(view, peekedId) : undefined;
  const openAdd = () => q.set({ [PEEK]: PEEK_ADD });
  const active = view.participants.filter((p) => p.active && !p.leftAt).length;

  return (
    <div className={s.page}>
      <SessionHead
        head={view.head}
        labels={view.labels}
        page="Chat"
        plate="session.chat"
        actions={<ActionBar label="Board actions"><Button icon={Plus} onClick={openAdd}>Add a tile</Button></ActionBar>}
      />
      <Text as="p" size="sm" tone="tertiary" tnum>
        {view.participants.length} {view.participants.length === 1 ? 'participant' : 'participants'} · {active} active
        {view.dev.on ? (joinable(view).length > 0 ? ` · development node: a conversation tile joins as ${joinable(view).map((r) => r.name).join(' or ')}` : ' · development node') : ''}
      </Text>
      <section className={s.board} aria-label="Board">
        {tiles.map((t, i) => (
          <TileBox
            key={`${tokenOf(t)}#${i}`}
            view={view}
            tile={t}
            first={i === 0}
            last={i === tiles.length - 1}
            onRemove={() => setTiles(tiles.filter((_, j) => j !== i))}
            onMove={(by) => {
              const next = [...tiles];
              const [moved] = next.splice(i, 1);
              next.splice(i + by, 0, moved!);
              setTiles(next);
            }}
            onPeek={(id) => q.set({ [PEEK]: `${PEEK_ITEM}${id}` })}
          />
        ))}
        <button type="button" className={s.addSlot} onClick={openAdd}>
          <Icon icon={Plus} />
          <Text tone="secondary">{tiles.length === 0 ? 'The board is empty: add a tile' : 'Add a tile'}</Text>
          <Text size="xs" tone="tertiary">a root&apos;s conversation, or an actor&apos;s inbox and outbox</Text>
        </button>
      </section>
      <Tail view={view} />
      <Drawer open={peek === PEEK_ADD} onClose={() => q.close(PEEK)}>
        {peek === PEEK_ADD && <AddTile view={view} onAdd={(t) => { q.set({ tiles: serializeTiles([...tiles, t], view), [PEEK]: null }, { replace: true }); }} />}
      </Drawer>
      <Drawer open={peeked !== undefined} onClose={() => q.close(PEEK)}>
        {peeked && <ItemPeek view={view} item={peeked} />}
      </Drawer>
    </div>
  );
}

/** An item by its id, in any conversation or stream. */
function findItem(view: SessionChatView, id: string): ChatItem | undefined {
  for (const c of view.conversations) { const it = c.items.find((i) => i.id === id); if (it) return it; }
  for (const st of view.streams) { const it = [...st.inbox, ...st.outbox].find((i) => i.id === id); if (it) return it; }
  return undefined;
}

const itemTitle = (it: ChatItem) => (it.what === 'said' ? `${it.speaker?.participant ?? 'A participant'}'s message` : it.what === 'reply' ? `${it.from}'s reply` : isQuiet(it) ? it.kind : `${it.kind} message`);

/* A tile: its head, its transcript or two, its foot. */

function TileBox({ view, tile, first, last, onRemove, onMove, onPeek }: {
  view: SessionChatView; tile: Tile; first: boolean; last: boolean;
  onRemove: () => void; onMove: (by: -1 | 1) => void; onPeek: (id: string) => void;
}) {
  const actor = view.actors.find((a) => a.name === tile.name);
  const root = tile.kind === 'root' ? view.roots.find((r) => r.name === tile.name) : undefined;
  // a participant the view names no root for is at the session's one root, when it has one
  const people = tile.kind === 'root' ? view.participants.filter((p) => p.root === tile.name || (p.root === undefined && view.roots.length === 1)) : [];
  const words = tileWords(tile);
  return (
    <section className={s.tile} aria-label={`${tile.name} · ${words}`} data-tile={tile.kind}>
      <header className={s.tileHead}>
        <span className={s.tileName}>
          {actor && <KindMark kind={actor.kind} instanced={actor.instanced} />}
          <ActorName name={tile.name} lane={actor?.lane} emphasis />
          <Text size="xs" tone="tertiary">{words}</Text>
        </span>
        {people.length > 0 && <People people={people} />}
        <span className={s.tileControls}>
          <IconButton size="sm" icon={ChevronLeft} label="Move earlier" disabled={first} onClick={() => onMove(-1)} />
          <IconButton size="sm" icon={ChevronRight} label="Move later" disabled={last} onClick={() => onMove(1)} />
          <IconButton size="sm" icon={X} label="Remove tile" onClick={onRemove} />
        </span>
      </header>
      {tile.kind === 'root' && root ? (
        <>
          <Transcript label={`${tile.name}'s conversation`} items={view.conversations.find((c) => c.root === tile.name)?.items ?? []} view={view} mode="conversation" onPeek={onPeek} />
          <Composer view={view} root={root} />
        </>
      ) : (
        <ActorStreams view={view} tile={tile} onPeek={onPeek} />
      )}
    </section>
  );
}

/** The participants in a conversation as a row of avatars with presence, the active first; past five a count. */
function People({ people }: { people: ChatParticipant[] }) {
  const sorted = [...people].sort((a, b) => Number(b.active) - Number(a.active));
  const shown = sorted.slice(0, 5);
  const active = people.filter((p) => p.active && !p.leftAt).length;
  return (
    <span className={s.people} aria-label={`${people.length} participants, ${active} active`} role="img" title={sorted.map((p) => `${p.identity} (${p.role}${p.active ? ', active' : ''})`).join(', ')}>
      {shown.map((p) => <Avatar key={p.id} subject={p.identity} presence={p.leftAt ? undefined : p.active ? 'active' : 'idle'} />)}
      {people.length > shown.length && <Text size="xs" tone="tertiary" tnum>+{people.length - shown.length}</Text>}
    </span>
  );
}

/** An actor tile: the inbox and the outbox, two columns (or the one side an inbox or outbox tile asks for). */
function ActorStreams({ view, tile, onPeek }: { view: SessionChatView; tile: Tile; onPeek: (id: string) => void }) {
  const stream = view.streams.find((st) => st.actor === tile.name);
  const both = tile.kind === 'actor';
  return (
    <div className={s.streams} data-both={both || undefined}>
      {(both || tile.kind === 'inbox') && (
        <div className={s.stream}>
          {both && <Label as="h3">In</Label>}
          <Transcript label={`${tile.name}'s inbox`} items={stream?.inbox ?? []} view={view} mode="inbox" onPeek={onPeek} />
        </div>
      )}
      {(both || tile.kind === 'outbox') && (
        <div className={s.stream}>
          {both && <Label as="h3">Out</Label>}
          <Transcript label={`${tile.name}'s outbox`} items={stream?.outbox ?? []} view={view} mode="outbox" onPeek={onPeek} />
        </div>
      )}
    </div>
  );
}

/* A transcript: its items in a box opened at the end, following new ones; scrolled up, a pill. */

/** How near the box's end counts as at it, in CSS pixels. */
const AT_END = 8;

function Transcript({ label, items, view, mode, onPeek }: {
  label: string; items: ChatItem[]; view: SessionChatView; mode: 'conversation' | 'inbox' | 'outbox'; onPeek: (id: string) => void;
}) {
  const box = useRef<HTMLDivElement>(null);
  const atEnd = useRef(true);
  const count = useRef(items.length);
  const [unseen, setUnseen] = useState(0);
  const toEnd = () => {
    const el = box.current;
    if (el) el.scrollTop = el.scrollHeight;
    atEnd.current = true;
    setUnseen(0);
  };
  useLayoutEffect(() => { toEnd(); }, []);
  useLayoutEffect(() => {
    const added = items.length - count.current;
    count.current = items.length;
    if (added <= 0) return;
    if (atEnd.current) toEnd();
    else setUnseen((u) => u + added);
  }, [items.length]);
  const onScroll = () => {
    const el = box.current;
    if (!el) return;
    atEnd.current = el.scrollHeight - el.scrollTop - el.clientHeight <= AT_END;
    if (atEnd.current && unseen > 0) setUnseen(0);
  };
  return (
    <div className={s.boxWrap}>
      <div className={s.box} ref={box} onScroll={onScroll} data-scroll>
        <ol className={s.items} aria-label={label}>
          {items.length === 0 && <li className={s.empty}><Text size="sm" tone="tertiary">{mode === 'conversation' ? 'nothing said yet' : mode === 'inbox' ? 'nothing asked of it yet' : 'nothing sent yet'}</Text></li>}
          {items.map((it) => <Item key={it.id} view={view} item={it} mode={mode} onPeek={onPeek} />)}
        </ol>
      </div>
      {unseen > 0 && (
        <button type="button" className={s.pill} onClick={toEnd}>
          <Icon icon={ArrowDown} size="sm" />
          {unseen} new
        </button>
      )}
    </div>
  );
}

const QUIET_ICON: Partial<Record<ChatItem['what'], IconGlyph>> = { call: Called, held: Held, refused: Refused, failed: Alert, joined: Joined, left: Left };

function Item({ view, item: it, mode, onPeek }: { view: SessionChatView; item: ChatItem; mode: 'conversation' | 'inbox' | 'outbox'; onPeek: (id: string) => void }) {
  const open = () => onPeek(it.id);
  const step = it.step !== undefined ? <a className={s.step} href={href(routes.step(view.head.app, view.head.id, it.step))}>step {it.step}</a> : null;
  if (isQuiet(it)) {
    return (
      <li className={s.quiet} data-what={it.what} data-item={it.id}>
        <span className={s.quietIcon}><Icon icon={QUIET_ICON[it.what] ?? Called} size="sm" /></span>
        <button type="button" className={s.quietText} onClick={open}><Text size="xs" tone={it.what === 'held' ? 'warn' : it.what === 'failed' ? 'bad' : 'tertiary'}>{quietWords(it, mode !== 'conversation')}</Text></button>
        <Time at={it.at} size="xs" />
        {step}
        {it.what === 'held' && it.hold?.url && (
          <span className={s.quietVerbs}>
            <ConnectVerbs app={view.head.app} session={view.head.id} now={view.asOf} hold={{ ...it.hold, ...(it.from ? { actor: it.from } : {}) }} />
          </span>
        )}
      </li>
    );
  }
  const actor = (name: string | null) => view.actors.find((a) => a.name === name);
  // who: in a conversation the speaker (a participant) or the root; in a stream the other end
  const other = mode === 'inbox' ? it.from : mode === 'outbox' ? it.to : it.from;
  const otherActor = actor(other);
  return (
    <li className={s.message} data-what={it.what} data-item={it.id}>
      <span className={s.who}>
        {it.speaker
          ? <Avatar subject={it.speaker.participant} presence={presenceOf(view, it.speaker.participant)} />
          : otherActor ? <KindMark kind={otherActor.kind} instanced={false} /> : <span className={s.outside} aria-hidden="true" />}
      </span>
      <span className={s.body}>
        <span className={s.byline}>
          {it.speaker ? (
            <><Text size="sm" weight="medium">{it.speaker.participant}</Text><Text size="xs" tone="tertiary">{it.speaker.role}</Text></>
          ) : mode === 'conversation' ? (
            <ActorName name={it.from ?? 'the session'} lane={otherActor?.lane} />
          ) : (
            <Text size="sm" tone="secondary">{mode === 'inbox' ? 'from ' : 'to '}{other === null ? (mode === 'outbox' ? 'the outside' : 'outside') : <ActorName name={other} lane={otherActor?.lane} />}</Text>
          )}
          {mode !== 'conversation' && <Tag mono>{it.kind}</Tag>}
          {it.for && <Tag name="only for">{it.for}</Tag>}
          <span className={s.meta}><Time at={it.at} size="xs" />{step}</span>
        </span>
        <button type="button" className={s.text} onClick={open} aria-label={`Open ${itemTitle(it)}`}>
          {it.text !== undefined ? <Text size="sm" as="span">{it.text}</Text> : <Text size="xs" mono tone="secondary" as="span">{payloadLine(it.payload)}</Text>}
        </button>
        {it.attachments && it.attachments.length > 0 && (
          <span className={s.attachments}>
            {it.attachments.map((a) => (
              <span key={a.ref} className={s.attachment} title={`${a.mime} · ${a.ref}`}>
                <Icon icon={Attachment} size="sm" /><Text size="xs">{a.name}</Text><Bytes bytes={a.bytes} size="xs" tone="tertiary" />
              </span>
            ))}
          </span>
        )}
      </span>
    </li>
  );
}

function presenceOf(view: SessionChatView, who: string): 'active' | 'idle' | undefined {
  const p = view.participants.find((x) => x.identity === who);
  if (!p || p.leftAt) return undefined;
  return p.active ? 'active' : 'idle';
}

/** The audience Join as mints for a role (ChatWords.joinAudience): one a development token can carry. */
const audienceOf = (r: ChatRole): string | undefined => joinAudience(r.admits);

/** The roles a development node's tile joins as: each with an audience a minted token can hold. */
const joinable = (view: SessionChatView): ChatRole[] => view.roles.filter((r) => audienceOf(r) !== undefined);

/* The composer: post as whoever the console is; on a development node, Join as a role first. */

function Composer({ view, root }: { view: SessionChatView; root: ChatRoot }) {
  const [text, setText] = useState('');
  const me = useMe();
  const writes = useSessionWrites();
  const w = useWrite();
  // whoever the console is (the operator, or who it acts as); the view's reader until the node has said
  const identity: ChatIdentity = me.who ? { identity: nameOf(me.who), audience: me.who.audience } : view.you;
  const admitted = view.roles.some((r) => r.admits.includes(identity.audience));
  const refused = root.refuses.includes(identity.audience);
  const posters = view.roles.filter((r) => !root.refuses.includes(r.name)).map((r) => r.name);
  const dev = view.dev.on;
  const submit = (e: FormEvent) => {
    e.preventDefault();
    const t = text.trim();
    if (!t) return;
    void w.run(() => writes.post(view.head.app, view.head.id, root.name, t)).then((ok) => { if (ok) setText(''); });
  };
  const join = dev && joinable(view).length > 0 && (
    <span className={s.actAs}>
      <Label>Join as</Label>
      {joinable(view).map((r) => (
        <ActAsButton
          key={r.name}
          variant="secondary"
          as={{ audience: audienceOf(r)!, name: r.name }}
          label={r.name}
          name={`Join ${root.name} as ${r.name}`}
          // already in the session under that identity (an earlier Join as): acting is enough
          then={(who) => (view.participants.some((p) => p.identity === who.subject && !p.leftAt) ? Promise.resolve() : writes.join(view.head.app, view.head.id, r.name, who, r.join))}
        />
      ))}
    </span>
  );
  if (!dev && (!admitted || refused)) {
    return (
      <footer className={s.foot}>
        <Text as="p" size="sm" tone="tertiary">
          {posters.length > 0 ? `${sentence(posters)} post here` : 'No role posts here'}; you watch
          {admitted && refused ? ` (${root.name} refuses ${identity.audience} at its door)` : ` (you are ${identity.audience})`}.
        </Text>
      </footer>
    );
  }
  const tone: TextTone = w.error ? 'bad' : refused ? 'warn' : 'tertiary';
  return (
    <footer className={s.foot}>
      {join}
      <form className={s.composer} onSubmit={submit} aria-label={`Post to ${root.name}`}>
        <span className={s.input}>
          <TextInput size="sm" aria-label={`Message to ${root.name}`} placeholder={`Message ${root.name} as ${identity.identity}`} value={text} onChange={(e) => setText(e.target.value)} disabled={w.busy} />
        </span>
        <Button size="sm" type="submit" icon={Send} disabled={text.trim() === '' || w.busy}>Post</Button>
      </form>
      <Text as="p" size="xs" tone={tone}>
        {w.error
          ? `The node did not take the post: ${w.error}`
          : refused
            ? `${root.name} refuses ${identity.audience} at its door: a post as ${identity.identity} will bounce.`
            : `posts as ${identity.identity} · ${identity.audience}${dev && !admitted ? ` (no role admits ${identity.audience}: join as one first)` : ''}`}
      </Text>
    </footer>
  );
}

const sentence = (xs: string[]) => {
  const words = xs.map((x) => `${x}s`);
  const s1 = words.length <= 1 ? words.join('') : `${words.slice(0, -1).join(', ')} and ${words[words.length - 1]}`;
  return s1.charAt(0).toUpperCase() + s1.slice(1);
};

/* The add drawer: a root and the role to act as, or an actor and which side; Add tile in the foot. */

function AddTile({ view, onAdd }: { view: SessionChatView; onAdd: (t: Tile) => void }) {
  const [kind, setKind] = useState<'root' | 'actor'>('root');
  const [side, setSide] = useState<'actor' | 'inbox' | 'outbox'>('actor');
  const [picked, setPicked] = useState<{ kind: 'root' | 'actor'; name: string } | undefined>(undefined);
  const chosen = picked?.kind === kind ? picked.name : undefined;
  const tile: Tile | undefined = chosen === undefined ? undefined
    : kind === 'root' ? { kind: 'root', name: chosen }
    : { kind: side, name: chosen };
  return (
    <>
      <DrawerHead kind="Board" title="Add a tile">
        <DrawerTabs label="What the tile shows" options={[{ value: 'root', label: 'A conversation' }, { value: 'actor', label: 'An actor' }]} value={kind} onChange={(v) => setKind(v as 'root' | 'actor')} />
      </DrawerHead>
      <DrawerBody>
        {kind === 'root' ? (
          <>
            <DrawerSection>
              <Text as="p" size="sm" tone="secondary">An exposed root&apos;s conversation{view.dev.on ? ', which its foot joins as any of the session\'s roles' : ''}.</Text>
            </DrawerSection>
            <DrawerSection title="Roots">
              <ul className={s.pick} aria-label="Roots">
                {view.roots.map((r) => (
                  <li key={r.name}>
                    <button type="button" className={s.pickRow} aria-pressed={chosen === r.name} onClick={() => setPicked({ kind: 'root', name: r.name })}>
                      <KindMark kind={r.kind} instanced={r.instanced} />
                      <ActorName name={r.name} lane={r.lane} />
                      <Text size="xs" tone="tertiary">{view.conversations.find((c) => c.root === r.name)?.items.filter((i) => !isQuiet(i)).length ?? 0} messages</Text>
                    </button>
                  </li>
                ))}
              </ul>
            </DrawerSection>
          </>
        ) : (
          <>
            <DrawerSection>
              <Text as="p" size="sm" tone="secondary">What an actor is asked and what it says, as it moves: the wiretap on its conversation, not its ledger.</Text>
            </DrawerSection>
            <DrawerSection title="Which side">
              <span className={s.actAs}>
                <Segmented label="Which side" size="sm" options={[{ value: 'actor', label: 'In and out' }, { value: 'inbox', label: 'Inbox' }, { value: 'outbox', label: 'Outbox' }]} value={side} onChange={(v) => setSide(v as 'actor' | 'inbox' | 'outbox')} />
              </span>
            </DrawerSection>
            <DrawerSection title="Actors">
              <ul className={s.pick} aria-label="Actors">
                {view.actors.map((a) => {
                  const st = view.streams.find((x) => x.actor === a.name);
                  return (
                    <li key={a.name}>
                      <button type="button" className={s.pickRow} aria-pressed={chosen === a.name} onClick={() => setPicked({ kind: 'actor', name: a.name })}>
                        <KindMark kind={a.kind} instanced={a.instanced} />
                        <ActorName name={a.name} lane={a.lane} />
                        <Text size="xs" tone="tertiary" tnum>{st?.inbox.length ?? 0} in · {st?.outbox.length ?? 0} out</Text>
                      </button>
                    </li>
                  );
                })}
              </ul>
            </DrawerSection>
          </>
        )}
      </DrawerBody>
      <DrawerFoot label="Tile actions" note={tile ? undefined : `Pick ${kind === 'root' ? 'a root' : 'an actor'} for the tile.`}>
        <Button variant="primary" icon={Plus} disabled={!tile} onClick={() => { if (tile) onAdd(tile); }}>Add tile</Button>
      </DrawerFoot>
    </>
  );
}

/* An item's drawer: who, to whom, when, the step, the payload. */

function ItemPeek({ view, item: it }: { view: SessionChatView; item: ChatItem }) {
  return (
    <>
      <DrawerHead kind="Message" title={itemTitle(it)} page={it.step !== undefined ? { href: href(routes.step(view.head.app, view.head.id, it.step)), label: `Open step ${it.step}` } : undefined} />
      <DrawerBody>
        {(it.text !== undefined || isQuiet(it)) && (
          <DrawerSection>
            {it.text !== undefined && <Text as="p" size="base">{it.text}</Text>}
            {isQuiet(it) && <Text as="p" size="sm" tone="secondary">{quietWords(it)}</Text>}
          </DrawerSection>
        )}
        <DrawerSection title="Facts">
          <DrawerFacts>
            <DrawerFact name="Kind"><Text size="sm" mono>{it.kind}</Text></DrawerFact>
            <DrawerFact name="From"><Text size="sm">{it.speaker ? `${it.speaker.participant} (${it.speaker.role})` : it.from ?? 'outside'}</Text></DrawerFact>
            <DrawerFact name="To"><Text size="sm">{it.to ?? 'the outside (the outbox)'}</Text></DrawerFact>
            <DrawerFact name="When"><Time at={it.at} form="precise" now={view.asOf} /></DrawerFact>
            {it.step !== undefined && <DrawerFact name="Step"><a className={s.step} href={href(routes.step(view.head.app, view.head.id, it.step))}>step {it.step}</a></DrawerFact>}
            {it.for && <DrawerFact name="Only for"><Text size="sm">{it.for}</Text></DrawerFact>}
          </DrawerFacts>
        </DrawerSection>
        <DrawerDocument label="Payload" value={it.payload ?? null} lines={Math.min(12, Math.max(3, JSON.stringify(it.payload ?? null, null, 2).split('\n').length))} />
      </DrawerBody>
    </>
  );
}

/** The live tail's line under the board; a view that does not follow (the node's) has none to speak of. */
function Tail({ view }: { view: SessionChatView }): ReactNode {
  if (view.tail === undefined) return null;
  if (view.tail === 'ended') return <Text as="p" size="xs" tone="tertiary">The session has ended; the tiles hold what was said.</Text>;
  return (
    <p className={s.tail}>
      {view.tail === 'following' ? <Status tone="live" size="sm" pulse>Following</Status> : <Status tone="warn" size="sm">Reconnecting</Status>}
      <Text size="xs" tone="tertiary">new messages join at the foot of each tile</Text>
    </p>
  );
}
