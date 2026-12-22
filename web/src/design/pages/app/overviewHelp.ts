/* The App Overview's section help (console/Help.tsx): what each section shows and the words it uses. */
import type { HelpTopic } from '../../console/Help';

export const OVERVIEW_HELP: Record<string, HelpTopic> = {
  participants: {
    title: 'Participants',
    lead: "The people and systems that may take part in a session, by role. The app's code names the roles; the configuration's role map says which identities hold each one.",
    terms: [
      ['principal', "The session's main role: by default, the one whose posts an exposed root takes."],
      ['at most N', 'How many participants may hold the role in one session.'],
      ['self join', 'A caller who holds the role may join a session without an invite.'],
      ['admits', 'The audiences (kinds of identity) the configuration lets hold the role.'],
      ['approves', 'The held tool calls a participant in this role may answer.'],
      ['exposed root', 'A top-level actor that takes posts from outside the session. Its row names the roles it takes posts from.'],
    ],
  },
  actors: {
    title: 'Actors',
    lead: "An actor is the app's basic unit: an inbox, a ledger of what it did, and the code that handles its next messages. This table lists the definitions the app declares; a session creates its actors from them.",
    terms: [
      ['agent', 'An actor whose behaviour is a model loop: it reads its messages, calls the model and its tools, and replies.'],
      ['actor', 'An actor whose behaviour is plain code, with no model.'],
      ['relay', 'A behaviour Arbor ships that passes messages between participants and actors, with no model.'],
      ['instanced', 'A root with one actor per key, each created the first time a caller addresses it by that key.'],
      ['exposed root', "A top-level actor that callers outside the session can post to. The exposed roots are the app's surface."],
      ['template, spawned by', 'A definition with no actor of its own until the named parent spawns one as a child for a task.'],
      ['may send to', 'A peer edge: this root may send messages to the named root directly.'],
    ],
  },
  sessions: {
    title: 'Sessions',
    lead: 'A session is one conversation with the app, opened through an ingress. It keeps the revision it was opened on until it closes. This section shows the rules every session of the app runs under.',
    terms: [
      ['partition', "How the app divides its sessions, for example a set per tenant. A partition is the app's unit of tenancy and of scale."],
      ['budget', 'The most one session may spend. When it is used up the actor parks, and an operator raises the cap or unparks it.'],
    ],
  },
  deployments: {
    title: 'Recent deployments',
    lead: 'A deployment is a change to where an ingress points. Each row is one change, the newest first.',
    terms: [
      ['ingress', "The named address callers open sessions through. It points at a label, a fixed revision or a split; latest is the system's own."],
      ['revision', 'What a session runs: one code release plus the configuration as published.'],
    ],
  },
  requirements: {
    title: 'Requirements',
    lead: "What the app's code needs the environment to supply before it can run. A requirement not met is marked.",
    terms: [
      ['vars', 'Values the code reads by name and the configuration sets.'],
      ['model roles', 'Names the code uses for a model; the configuration says which model fills each.'],
      ['grants', 'Imports of capabilities the environment must allow before the code may use them.'],
      ['prompts', 'Prompts the code expects from the prompt store or a service, not from its own source.'],
    ],
  },
  configuration: {
    title: 'Configuration',
    lead: "Everything an operator changes without a code release, as flat keys. The rows are the keys this revision sets; every other key takes the node's default.",
    terms: [
      ['role.<name>', 'The role map: which identities hold the role.'],
      ['draft', 'Pending changes, not yet published. Publishing a draft makes a new revision.'],
    ],
  },
  prompts: {
    title: 'Prompts',
    lead: "The prompts the app's agents read, and where each one comes from.",
    terms: [
      ['from the store, version N', "The prompt is a record in the node's prompt store; N is the version this revision reads."],
    ],
  },
};
