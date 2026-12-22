// view/chat (docs/2026-11-08-design-console-views.md §5; the card, docs/2026-11-07-design-console-pages.md §3.8.6):
// the session's conversations, for the board of tiles. Its own file beside
// views.ts (the conventions are §1's: instants as ISO strings, a list in its
// natural order, here the order things were said, oldest first).
//
// §5's row carries: the exposed roots; the participants and their seats; per
// root the conversation (participants' messages and the root's outbox in
// order, speakers by the speaker rule, attachments, a held call as a marker);
// an actor's inbox and outbox as a live stream; whether the node is a
// development node (where a tile joins a conversation as any of its roles,
// console/identity.ts minting the identity); the post route per root. What the page needed beyond
// that is marked "an addition" below, each with its reason; docs/2026-11-08-design-console-views.md
// §5 has the line.
import type { Lane } from '../values/ActorName';
import type { ActorKind } from '../KindMark';
import type { Iso, SessionHeadFacts } from './views';

/**
 * The route a conversation tile's composer would call, by its name in the
 * route table (httpapi/server.go): `messages.post`, POST
 * /v1/apps/{app}/sessions/{id}/agents/{agent}/messages (through @arbor/client's
 * session.post), as the identity the tile posts as; the node names
 * `roots.post`, a post to a root by its name.
 */
export type ChatRoute = 'messages.post' | 'roots.post';

export interface SessionChatView {
  /** When the node read it: the page's "now" for every relative time. */
  asOf: Iso;
  /**
   * The session's head, its labels and step count (an addition, as the ledger's
   * and the topology's carry them): a child page draws the session's full head
   * and the Stand from its own view.
   */
  head: SessionHeadFacts;
  labels: { key: string; value: string }[];
  steps: { count: number };
  /**
   * Whether the node runs in dev mode: a conversation tile then offers Join as
   * each of the session's roles (the node mints the identity, POST
   * /v1/dev/tokens; dev tokens are minted, never listed). Outside it a tile
   * posts as whoever the console is, where a role admits them.
   */
  dev: { on: boolean };
  /** The operator reading: their identity and audience, so a tile outside dev mode says whether they may post. An addition (§5 says "you" nowhere; `me` on the session's read). */
  you: ChatIdentity;
  /** The session's roles (`roles` on the session's read): who may take each, how it is entered. The composer's and the act-as picker's source. */
  roles: ChatRole[];
  /** The exposed roots, in declared order: the default board is one conversation tile each. */
  roots: ChatRoot[];
  /**
   * Every actor, for an actor tile's picker (the tree's reading order). An
   * addition: §5 names the actor tile's stream but not the list to pick it from.
   */
  actors: ChatActor[];
  /** Everyone who joined, present or left, with their presence. */
  participants: ChatParticipant[];
  /** Per exposed root, its conversation in the order it was said. */
  conversations: { root: string; items: ChatItem[] }[];
  /** Per actor, its inbox (what it was asked: the messages its steps consumed) and outbox (what it sent), each oldest first. */
  streams: { actor: string; inbox: ChatItem[]; outbox: ChatItem[] }[];
  /** Whether the read follows the session: `following` while it runs, `ended` once closed. An addition, as the ledger's tail. The node's view does not follow: only `ended` is known. */
  tail?: 'following' | 'reconnecting' | 'ended';
}

export interface ChatIdentity {
  identity: string;
  audience: string;
}

export interface ChatRole {
  /** The role's name (`customer`, `employee`): `Participant.Role`. */
  name: string;
  /** The audiences it admits, as pinned (`SessionRole.Admits`). */
  admits: string[];
  /** How it is entered (`ParticipantRole.Join`). */
  join: 'self' | 'invite';
  /** How many may hold it at once (`ParticipantRole.Max`); none: no limit. */
  max?: number;
}

export interface ChatRoot {
  name: string;
  kind: ActorKind;
  instanced: boolean;
  lane: Lane;
  /**
   * The roles its door turns away now (`AgentState.Inbox`, its `refuse`): a post
   * as one of them bounces, so the tile says so before the operator types
   * (2026-11-09-proposal-console-model.md §2.4's GAP for Chat). An addition.
   */
  refuses: string[];
  /** The route a post to it calls. */
  post: ChatRoute;
}

export interface ChatActor {
  name: string;
  kind: ActorKind;
  instanced: boolean;
  lane: Lane;
  /** An exposed root: its tile is a conversation; any actor may also be watched as in and out. */
  root: boolean;
}

export interface ChatParticipant {
  /** The seat-holder's short id (`p1`). */
  id: string;
  identity: string;
  audience: string;
  /** The role held (the model's word; the overview's view calls it the seat and names the actor). */
  role: string;
  /** The root they are joined at; none: the node's participant row names none. */
  root?: string;
  joinedAt: Iso;
  /** Their last message or call; none: nothing yet. */
  lastActiveAt?: Iso;
  /** Within the session's live window: the avatar's presence. */
  active: boolean;
  /** Left the session (`Participant.LeftAt`): kept, greyed. */
  leftAt?: Iso;
}

/**
 * One item of a conversation or a stream, in the order it was said.
 *
 *   said      a participant's message (`user_msg`) to the root, its speaker named
 *   reply     the root's outbox: what it said to the outside
 *   message   between actors: in an actor's stream, a message in or out
 *   call      a recorded tool call the root made: a quiet line
 *   held      a call in the root's tree waiting on a human: a quiet line the
 *             participant sees too (*waiting on approval*)
 *   refused   a message the root's door turned away: a quiet line
 *   failed    a turn in the root's tree that failed: a quiet line
 *   joined, left   a participant came or went (`participant_joined`/`_left`)
 */
export type ChatItemKind = 'said' | 'reply' | 'message' | 'call' | 'held' | 'refused' | 'failed' | 'joined' | 'left';

export interface ChatItem {
  /** Stable across reads: the message's id, or the step and slot it came from. */
  id: string;
  at: Iso;
  what: ChatItemKind;
  /** The message or outbox kind (`user_msg`, `reply`, `handoff`, `child_report`). */
  kind: string;
  /** The session-wide step that consumed it (a message in) or wrote it (a reply, a send, a call); none for a platform event. */
  step?: number;
  /** The sending actor; null: from outside. */
  from: string | null;
  /** The addressee actor; null: the outside (the outbox). */
  to: string | null;
  /** Who spoke, by the speaker rule: a participant and the role they spoke as. */
  speaker?: { participant: string; role: string };
  /** The prose, when the payload has a text (a message, a reply); none: the page shows the kind and the payload. */
  text?: string;
  /** The payload whole, for the item's drawer; none: it carried none. */
  payload?: unknown;
  /** The tool, for a call or a held call. */
  tool?: string;
  /** Plain words for a quiet line's detail (a refusal's reason, a failure's). */
  detail?: string;
  /** Blobs it carried (`art_<sha256>`), shown inline. */
  attachments?: { ref: string; name: string; mime: string; bytes: number }[];
  /**
   * A held call that waits on a person to connect a provider (its payload's
   * `connection`): the connection, the authorize link (none: this reader may
   * not answer), the call and when it was held (the link's clock), whose
   * connection it is. docs/console-handoff.md "Connections, N3".
   */
  hold?: { connection: string; url?: string; callId?: string; since?: Iso; holder?: 'participant' | 'partition' | 'app' };
  /**
   * A held call that was in flight when its node restarted (its payload's
   * `interrupted`): the runtime asks a person whether to run it again, not the
   * tool. docs/console-handoff.md "A call in flight at a crash".
   */
  interrupted?: true;
  /** Who outside may read it (`Send.For`); none: every participant. 2026-11-09-proposal-console-model.md §2.7's GAP for Chat: a reply for one participant only. */
  for?: string;
}
