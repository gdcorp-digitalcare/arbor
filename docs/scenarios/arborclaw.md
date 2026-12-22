# Arbor Claw

This is an OpenClaw/Hermes like assistant built on the Arbor framework.

Richard has a few daily tasks we would like to automate with an AI Assistant.  Additionally, he would like to have an interface where he can consult with that assistant and the assistant is aware of the results of scheduled tasks, recent ad hoc tasks, Richard's preferences, etc.  The goal of the assistant is to have it grow smarter over time.  Additionally, Richard is not made of money and needs guardrails to prevent any one specific workload from blowing his LLM budget.  Richard would also like to make use of open weights models running on his local laptop as much as possible, with the ability to leverage more sophisticated Foundation Models like Claude Sonnet and Opus for more complex tasks.

At a minimum, Richard would like to have a few reports generated daily to help him stay current on weather, news, and personal events.  The "morning brief" should be a collection of top-news, weather at his current location (and if different than home, weather at home), top news stories for the day (he has an NYT subscription, which could be used), top AI news+projects+business related stories, his employer's stock price, the Dow Jones and S&P 500, and finally calendar events for the day.  He would love to include things like recaps/summaries from his work email and slack, but doesn't think that will be possible based on company restrictions.

During the course of the day, Richard is going to record notes about his day and possibly write a retrospective for the day.  These are context mineable for preferences and memory. Eventually, Richard will want to use a smart agent to be a life coach that analyzes his daily activity (at the moment via his note-taking) providing thoughtful guidance.  But for the moment, this data will be used for a "Nightly Wrap Up," a digest of what happened and thoughts for the next day.  It would be great if this carried through in the morning brief (like tasks on deck, thoughts to take with you through the day).

Personalization is key with this system.  The agents should learn from what Richard clicks or thumbs down on article recommendations and feedback on his day.  This should adapt the agent over time to narrow on his preferences, but not be overrestrictive creating an information bubble.  In fact, Richard would love a little randomness, taking risks by suggesting orthogonal topics and even some weird stuff (keep it interesting).

The assistant will run for months, if not years, and needs to be sustainable.  Ideally it gets better over time by using memory, tuning prompts for better results, and stabilizing cost (not increasing over time).

Richard would like to interact with the assistant through a custom UI interface, and ideally have it integrated with other tools that can report activity -- like Claude Code where he does a lot of his work, Claude Desktop, bash/shell history, and maybe other tools.  The UI interface should be minimalist, functional, productive.  Reports should show up in a dashboard with metrics, insights, and other relevant data showing up in secondary or tertiary locations.  Some things like news, weather, etc. should be refreshed regularly (like every 4-6 hours), unless there is a relevant civilization-threatening event (that should get a "greater than primary" treatment).

The assistant should have limited control of Richard's local machine - ideally through a Claude Code integration.  Richard would like to use his subscription account (activated through `claude -p`) to perform long-running ad hoc tasks.

Finally, the system should learn over time, particularly on specific topics.  This isn't just memory, it's about identifying the nouns that are important in Richard's life and assembling a dossier on them.  Those nouns become artifacts that can be consulted by agents when they need more context for analysis or actions.

## Chair - Richard the developer

Richard needs this thing to run on his laptop, but not as a dev environment.  He relies on this tool to run his life, which means it needs to start/stop with the laptop, log in standard locations, alert user on errors/significant problems.  Since Arbor is a generic framework with no specific deployment target (and could even theoretically support windows), Richard decides that what he needs is two services, managed by launchd on macOS: the Arbor node on SQLite, and a glue service that binds the OS and plugins to Arbor and serves the user interface Richard uses.

Richard has a workflow for managing this process.  He develops the app using the standard `arbor dev` processes.  Since data is valuable and costly to produce, he often clones it from his "local prod" system for testing.  "local prod" is an environment target.  When he's got changes he's ready to deploy, he uses the standard Arbor deploy process to move the code to that instance.

It's also a stretch to say Richard is the primary developer.  Most of the time, Claude Code is doing the work.  CC will update the code, use the Arbor cli to make updates, validate builds, etc.

## Chair - Richard the operator

For the most part, Richard is hands-off when it comes to the local Arbor instance.  His primary interface is the app he built around Arbor, that is his daily planner, news source, coach, etc.  In fact, Richard generally understands the health of his Arbor instance through that interface, which propagates metrics from Arbor like cost, storage size (of the sqlite db), and standard telemetry like latency and errors.  Richard is so hands-off, he even put his developer hat on and had Claude Code add an Arbor app to monitor the health of Arbor itself, which will automatically post operation updates like "things to look at before they catch on fire" to Richard which get aggregated in the daily reports.

Richard does occasionally open the "local prod" Arbor console (which his app provides direct deep-links to for relevant data).  Typically, he does this to see why a tool call returned a strange result or add a special instruction to a prompt.  The Arbor console is also a great place to look at the app in aggregate, like the number of LLM calls made daily, the split between local models and his Cloudflare gateway, etc.

## Chair - Richard the user

Richard spends most of his time on his personal assistant dashboard.  When he visits that page at https://me.local, he immediately views the latest report (either a daily or nightly), which includes the weather, news, events for that day, and outstanding tasks.  The page is laid out like a newspaper, with secondary and tertiary content in the right column and below the daily briefs.  Those sections include things like telemetry for the app, words of wisdom, etc. - bits of everything.  Richard the user is thinking about filing a ticket with Richard the developer to use AI to prioritize the layout on this screen based on the latest data and its relevance.  Richard uses actions on the page to "acknowledge" content so that the AI knows it was seen and is free to remove or deprioritize content. This includes a "pin" action that means "Richard wants to keep this around."

Richard knows that for the AI to get better it needs context.  He has a "quick input" mode that allows him to submit notes, images, and files as context.  He especially likes to use voice-to-text to speak his mind, and the AI knows the medium and corrects the input based on context, like mapping "Brandy" to "Brandee" -- the correct spelling of his wife's name.

Finally, Richard uses a chat input to "Command" his personal assistant.  This can be done using separate sessions, similar to Claude Desktop.  Each session can operate independently, executing tasks, crunching on the results.  Richard gets notifications from the app when these tasks complete.  A session is more than just a bucket for executing tasks.  It's also a means for Richard exploring his life in an ad hoc manner.  He's also able to change the app (in minor ways) by investigating results, tuning prompts, setting memories -- all done through the Arbor agent system, even though he is using the upstream app.

## Decisions these chairs settled

### From the developer's chair

- **An on-laptop production environment is not the dev node.** `arbor dev
  watch` runs a disposable node whose revisions are thrown away; an assistant
  that runs for years cannot live there. "Local prod" is a long-lived local
  service with its own database and port, added to the project as an
  environment by name and deployed to like a remote one. The dev node stays
  what it was.
- **Where Arbor stops.** Arbor acts only inside a step, on a message that
  woke an actor; a timer counts, since it is a message. Everything that has
  to happen with no message in flight is the integration's: watching a
  directory, hooking a tool, starting and stopping the process, waking a
  closed browser, knowing where Richard is. Everything that is an actor's
  doing, the record of it, and the operator's view of that record is
  Arbor's. An integration that re-implements the second is wasting effort;
  one that reaches past the API to touch it is a bug.
- **Two services, one node.** Arbor ships no macOS packaging, and should not:
  the glue service is the layer above in its smallest form. It holds the
  service token, watches the file system and the tools that report activity
  (Claude Code hooks, shell history), posts what it sees in as a participant,
  answers the machine's client tools, subscribes to sessions to raise
  notifications, reads the node's health, and serves the dashboard. Start,
  stop, logs and alerts for both services are its job.
- **The schedule lives in Arbor, not in launchd.** One session that never
  closes holds a scheduler actor with no model: it re-arms a delayed self-send
  for each schedule and spawns a child per job (the morning brief, the
  four-hourly refresh, the nightly wrap-up). The child does the work, writes
  its report as an artifact, reports back and terminates. That session grows
  by a few steps a day, so the "session that never closes" question shrinks
  to a ledger of a few thousand steps a year, which needs nothing new.
- **Cloning local prod into dev.** A single-node Arbor is one database file
  and one blob directory, so a clone is a copy, and it should be one CLI
  verb. The per-session archive export and import already planned is the
  same thing between nodes that do not share a disk.
- **The CLI is for an agent as much as for Richard.** Claude Code does most
  of the developing, so every command is non-interactive, prints JSON on
  request, exits by error category, and the docs ship in the CLI. Nothing in
  the workflow needs the console.

### From the operator's chair

- **Health is read through the app.** The admin reads for metrics, traces,
  stats and a session's costs exist; the glue service reads them with an
  admin-class token and the dashboard renders them. What is missing is the
  node's own storage (database and blob size) as a metric.
- **Arbor's own API from inside an actor.** The health-monitor app and the
  assistant that tunes its own prompts (the user's chair) are two apps that
  want the same thing: to read stats and ledgers and write overrides and
  prompts from actor code, acting with a granted identity, every call
  recorded. Two apps make it a module (`arbor:node`), not two hand-rolled
  clients. It is native: the module calls the use cases in-process, since
  they are protocol-agnostic by design; an app never reaches its own node
  over HTTP.
- **An app may tune itself; only another app may change its structure.**
  The assistant writes its own overrides and memories and never its code.
  A steward app that watches this app's sessions, stages drafts, trials
  them against recorded sessions and asks Richard to release is what Claude
  Code does with him in the loop today, made into an app, and it is the
  third want for `arbor:node`.
- **Apps on one node talk through the front door.** The monitor posts to the
  assistant as a participant with a service token, or leaves artifacts the
  dashboard reads. No outbound target is needed on one laptop.
- **The console's URLs are a contract.** A session, a step, a tool call, a
  prompt and a revision each have an address the app may deep-link to, and
  the console keeps them across its own releases.
- **Aggregates the console cannot show yet.** Stats group by app, revision
  and gateway. This chair wants calls per day split by provider and model
  (local versus the gateway); the facet is already on every span, so the
  grouping is the gap, beside the per-actor rollup the RPG operator asked for.
- Why a tool call returned a strange result is the exchange record, which
  exists; the special instruction is an override, which exists.

### From the user's chair

- **The report is an artifact**, written by the job's child and read by the
  dashboard as the latest of its kind. The newspaper layout, and the ticket
  to have AI order it, are the app's.
- **Acknowledge and pin cost no model.** They are client events to an actor
  that keeps the dashboard's state; an actor is a function, only an agent
  calls a model, so a click is one step and nothing on the meter. The agents
  read that state when they next run.
- **Quick input.** Text and voice are user messages, and the correction by
  context (Brandee) is memory plus the model. Images and files are written
  to artifacts first and the message names them; a user message carries text
  only today, so a message that references artifacts is a small gap at the
  SDK and the edge.
- **Commands are sessions.** The app opens one per command (a caller opens a
  session, an actor does not), the root ends it when the task is done (the
  completion decision from the RPG chair), and the glue service, subscribed
  to the stream, raises the notification even with the browser closed.
  Awareness across sessions is memory at app scope and the artifacts, not a
  shared session. A hosted Loa would want the outbound target here; a laptop
  does not.
- **Changing the app from inside a conversation.** Setting a memory is a
  tool and exists. Tuning a prompt and investigating results are the
  assistant acting on its own node with Richard's authority, through the
  same module the monitor uses. The rule: the assistant edits overrides and
  memories, never code; every edit is a recorded call in its ledger and an
  override the console and `arbor pull` show. Richard is this node's admin,
  so no approval stands in the way; for anyone else, the app decides.
- **Prompts and memory are the product's nouns here, not a leak.** This
  app's domain is "AI assistant", so tuning a prompt and setting a memory
  from the dashboard is the product doing its job. The app keeps a simpler
  model of an assistant (its instructions, what it remembers, what it did)
  and Arbor does the heavy lifting underneath. Which Arbor nouns an app
  shows is the app's call, every time.
