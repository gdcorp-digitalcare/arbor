# RPG Builder and Play

Richard wants to build an RPG game engine powered by AI on Arbor. This is the
builder's chair: the editor, the CLI and a local node. No console. The
operator's and the player's chairs are separate scenarios.

## Starting

Richard initializes the project. A local environment comes with it: an
embedded node on SQLite that is also the project's npm registry. The remote
environments are whatever his setup decides, named whatever he likes.

```bash
> arbor init --name rpg
Created rpg/ with a local environment.
> cd rpg
> arbor env set --name test --host test.myarbor.com
> arbor env set --name prod --host myarbor.com
```

The scaffold is a fully functional, minimal app, so the first lesson in using
Arbor is code that already runs:

```bash
> ls -lah
drwxr-xr-x@    - rclayton  8 Oct 22:02   -I  src/
drwxr-xr-x@    - rclayton  8 Oct 22:02   -I  test/
drwxr-xr-x@    - rclayton  8 Oct 22:02   -I  prompts/
drwxr-xr-x@    - rclayton  8 Oct 22:02   -I  node_modules/
.rw-r--r--@  429 rclayton  8 Oct 21:54   -- 󰊢 .gitignore
.rw-r--r--@  10k rclayton  8 Oct 21:54   --  LICENSE.txt
.rw-r--r--@ 1.5k rclayton  8 Oct 21:54   --  arbor.yaml
.rw-r--r--@ 7.2k rclayton  8 Oct 21:54   -- 󰂺 README.md
.rw-r--r--@ 1.1k rclayton  8 Oct 21:54   -- 󰂺 package.json
.rw-r--r--@ 1.5g rclayton  8 Oct 21:54   -- 󰂺 package-lock.json
```

`arbor.yaml` is the project: its name, its npm scope, its environments, and
the app's **default settings** (prompts, roles, budget, module options). The
defaults travel with the bundle, so every environment has something to start
from. `package.json` carries the bundle's version, semver, which is also the
version of the package other code installs.

Richard still needs some help because he's a dunce. He has two options:

1. Rich documentation out of his editor via TypeScript + tsdoc.
2. The Arbor CLI, which ships the docs, so an agentic coder can read them the
   same way he does.

```bash
> arbor docs search --query "actor ingress registration"
```

But Richard really just has Claude do this for him:

```bash
> claude -p 'consult `arbor docs` and tell me how to register an ingress for an actor'
```

## The loop

Richard starts modifying his code. He wants immediate feedback, so he puts
Arbor into red-green-refactor mode. Every change he makes is built, tested and
deployed to the local node. Local revisions are disposable; nothing here goes
anywhere else.

```bash
> arbor dev watch
Building: rpg@0.1.0 (b7e1…) - OK, 310ms
Testing:
- "should not let players look at dm notes" - OK, 10ms
- "should be super awesome" - OK, 5ms
2/2 passes
Deploying to local:
- revision 57 - OK, 25ms
- latest -> 57
App: http://localhost:8787/v1/apps/rpg?label=latest
Package: @arbor/rpg@0.1.0 at http://localhost:8787/npm/
Watching for changes...
```

The tests in `test/` run the actors in Node against recorded sessions, with
model calls served from the record, so they cost nothing and run on every
save.

Now he wants to talk to it. The local environment is the default, and the
app's entry is the app's, so he says nothing about either:

```bash
> arbor session open --app rpg --as player --name richard
Session e826e6d8-cc05-4cde-8c1b-cb7a3ab7c991 created; it is the one --resume means.
You are "richard" in the "player" audience. The API takes this token directly:
eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJp...dfQ.<signature>
> arbor session send --resume --message "heyo"
Message received.
> arbor session send --resume --message "I'm ready to do some magic."
Message received.
> arbor session watch --resume
- 20261009T14:58:00.000Z [player:richard] heyo
- 20261009T14:58:04.000Z [actor:dm] Hello, how can I help you?
- 20261009T14:58:06.000Z [player:richard] I'm ready to do some magic.
- 20261009T14:58:18.000Z [actor:dm] Cool your jets broheim. We've got stuff to do first
[ctrl-c]
> arbor session send --resume --message "What do I have to do?" --wait-next-from dm
- 20261009T14:58:22.000Z [player:richard] What do I have to do?
- 20261009T14:58:45.000Z [actor:dm] We need to create characters first.
```

## Adding memory

A capability is code. Richard adds it to the bundle and the next save picks
it up:

```ts
export default bundle({ app: 'rpg', roots: [dm], entry: dm, uses: ['memory'] });
```

```bash
> arbor dev watch
Building: rpg@0.1.0 (c02a…) - OK, 290ms
  memory is now used. Its options and their defaults: `arbor docs memory`.
```

He wants a smaller retention. Settings commands edit `arbor.yaml`, so the
change is a default for every environment, carried by the next deploy:

```bash
> arbor settings set memory.max_items 42
arbor.yaml: memory.max_items = 42 (a default; deploys carry it to every environment).
```

## Promoting

He's tested the app locally and is ready to deploy to test:

```bash
> arbor deploy --env test
Building: rpg@0.2.0 (c02a…) - OK, 300ms
Testing: 2/2 passes
Deploying to test:
- bundle rpg@0.2.0 - uploaded (the node builds from sources)
- test is missing a value the bundle needs: models.smart
  Set it once for this environment: `arbor settings set models.smart <model> --env test`
```

Environment values are the node's, set once and never in the repo: which
provider, which key, which model is "smart" here. The requirements check
says what is missing, and nothing more.

```bash
> arbor settings set models.smart anthropic/claude-sonnet-5-5 --env test
test: models.smart = anthropic/claude-sonnet-5-5
> arbor deploy --env test
Deploying to test:
- revision 12 (bundle rpg@0.2.0) - OK, 50ms
App: https://test.myarbor.com/v1/apps/rpg?revision=12
Release it with `arbor label set latest --revision 12 --env test`.
Other labels stage and test versions before users see them.
```

Revisions are monotonic per environment: a bundle plus that environment's
settings, numbered as they are minted. Labels are the movable names on them,
and an ingress targets a label, a revision, or a split across either.

```bash
> arbor label set latest --revision 12 --env test
test: latest -> revision 12
New sessions that name nothing else get latest.
```

Promoting to prod is the same bundle by reference, no rebuild, so what was
tested is what ships:

```bash
> arbor deploy --env prod --release 0.2.0
Deploying to prod:
- bundle rpg@0.2.0 - already built (c02a…)
- revision 31 (bundle rpg@0.2.0) - OK, 50ms
> arbor label set latest --revision 31 --env prod
prod: latest -> revision 31
```

Later, an operator tunes the dm's prompt in prod. The override survives
deploys. When Richard wants to keep it, he pulls it back into the repo, where
it becomes the default the next deploy carries everywhere:

```bash
> arbor pull --env prod
prompts/dm.md: updated from prod's override (set by jlee, 2026-10-12)
arbor.yaml: no changes
```

## Building on it

Now Richard wants to create his own application that interfaces with Arbor.
He starts by importing the app he just deployed into his React app. The
package name is the same in every environment; only the registry moves:

```bash
> arbor npm setup --app rpg
NPM is configured to source @arbor/rpg from the project's environments:
- .npmrc        -> local  (http://localhost:8787/npm/)
- .npmrc.test   -> test   (https://test.myarbor.com/npm/)
- .npmrc.prod   -> prod   (https://myarbor.com/npm/)
Use the matching .npmrc.* for the target environment in your CI pipeline.
Run `npm i` to load @arbor/rpg and its peer, @loaapp/arbor-client.
> npm i
```

```ts
import { rpg } from '@arbor/rpg';
const game = rpg.connect({ token });
const session = await game.sessions.open({ as: 'player' });
```

## Operator

After a month of usage, the operator, Jim, is wondering why his Anthropic bill is so high.  Jim goes to the Arbor console to look at LLM spend across apps.  The `rpg` app is by far the biggest source of spending.  However, the `rpg` app is also the biggest source of revenue for the company.  Jim is aware that even small changes to these agents can have a big impact on the user experience, which could cascade into a loss of active users, and the company getting shuttered.

Jim investigates by entering the `rpg` app console.  Jim can see the average cost per session and actor.  The narrator actor is the most expensive, averaging 40% of the session cost.  Jim finds an abnormally expensive session and digs into the conversations during that session.  Cursory analysis shows that narrator responses are very large.  The model is providing excessive exposition between scenes, as well as, generating dialog responses 2-3x larger than the user's message.  Jim is starting to realize the narrator is not only costly and overly verbose, but it's also degrading the user experience.

Jim decides to try two things.  First, he tries changing the model.  Instead of using Claude Sonnet 5.0, he changes the model to Qwen 3.8 max.  Qwen is cheaper than Sonnet 5, and should generally be as strong for the narrator experience.  Next, Jim decides the narrator prompt needs tuning.  Jim opens the app and updates the narrator's prompt.  He adds a few lines like, "Make your response sizes proportional to the player's unless the situation demands a longer response."  Jim needs to test the changes.  He tags the revision as "exp-narrator-changes".  Jim goes back to the previous session.  Jim navigates to the ledger, finds a player message, then clicks the "fork" button on the right.  He chooses to override the session's revision by selecting `exp-narrator-changes` from the dropdown.  He then presses, the "Fork" button.

Jim lands in the new session.  Since the session was forked from a user message, the narrator actor has a message in its inbox and processes it with the new setting changes.  Jim is able to see how the changes impacted the output.

Not happy with the results, Jim then jumps in a time machine and travels a month in the future.  Jim decides he needs to tune the model and prompt settings trying numerous variants.  He goes to a special tool in the app's settings.  He clicks "Auto Tune" and describes the change he is trying to affect: "I need the narrator to be less chatty and cost less money."  An AI agent proposes 10 variants to trial and a fitness function for evaluating results.  The agent finds a few sessions with target entries to fork from.  It runs the variants against those sessions+epoch, evaluating the next result.  However, instead of polluting the pool of active sessions, the data is archived immediately and tagged as variants of the trial.  Jim reviews the results and agrees to the prompt and model changes.  The changes are applied and revision created.

## Participant

Amy and Isha signup to play the "Axes and Allies" campaign on https://rpg.funstuff.com (a website with its own backend that leverages Arbor to run campaigns).  The campaign is a pay-as-you-go RPG where you set an initial limit (Amy paid $20) and you can play until your credits run out.  Amy is playing on her laptop and Isha has an iPad.  They also have pen and paper for taking notes.  Amy and Isha are at the same table (it's funner to talk/play in person), but they both like to have their own interface into the game.  Amy takes the role of party leader, and initiated the campaign. The app starts by laying out the initial scene, using a pre-baked audio track with dramatization to get the players into the setting.  The narrator ends the initial scene with, "and we find two characters at a crossroads, coming from different directions, but with the same intent. Let's start by determining who these two characters are..."

The app begins character creation.  This is a guided tour of the character sheet, with suggestions coming back from an AI facilitator.  The players have the option of reading text on the screen or hearing the voice of the AI through a TTS interface.  Likewise, the characters either type inputs or press the microphone to speak back to the facilitator.  To keep the flow moving and keep every player involved, the facilitator elicits information from each player in turn.  This way Amy can say "I want to be super strong like a barbarian" and Isha can say "I was thinking the same thing!"  The facilitator can recommend "having a balanced team is essential in this campaign; I highly recommend someone be a stealth rogue or a crafty wizard."  Amy and Isha debate their roles and decide Isha becomes a barbarian named "Gronk" and Amy the wizard "Tazzlenooth".

After character creation is done, the facilitator confirms the players want to move onto the first scene.  The players are excited to proceed and say "yes!"  The narrator returns and describes the setting, "Gronk and Tazzlenooth find themselves at the crossroads leading to Farnhelm to the north and Issil to the east.  Do Gronk and Tazzlenooth know each other?"  The narrator establishes the characters' relationships and puts them on a shared objective to reach Issil.  As the narrator describes the travel down the road, it abruptly stops. "Tazzlenooth - I need you to roll for perception.  You are not stealthy and don't have high awareness, so this will be rolled at a disadvantage."  Amy resolves the die roll and the players begin a random encounter.  The session ends with light combat, a small side quest, and the players finally reaching Issil.  At this point, the play has gone on for two hours.  Both Amy and Isha are tired and ready to stop.  Both players independently change their status - "checking out."  The narrator starts to wrap the session, "Would the players like to pause the session where we are currently at?  Or would you like me to quickly wrap up this session?"  Both Amy and Isha say, "wrap it up quickly."  The game engine finds a natural stopping point and guides the narrative to that point.  The narrator announces, "Gronk and Tazzlenooth end their day in the Half-Wit's Pint, a local tavern frequented by sell-swords and other unsavory characters.  They negotiate a bed in the attached Inn and settle down for the night."

At that point, the game transitions to a session close view.  The view provides a summary of what happened during the session, experience gained by the characters, loot collected, and a bullet list of active objectives and side quests.  Most importantly, it shows the remaining credits available and a brief hook into what they can expect in the next session.

A week later, Amy and Isha are ready to get back to their campaign. They liked the experience so much, they brought their friend Jose to join the party.  Isha recharges the credits, and Jose is invited to the party.  Jose is given the option to create his character through the narrator, or add a bit of mystery and develop it on his own.  Jose decides to do it on his own.  "I want to be a barbarian!"  to which the facilitator remarks, "why do all of you want to be barbarians?" All jokes aside, Jose is informed of the team makeup and a recommendation that a rogue would be a better fit.  Jose heeds the recommendation with a twist...he will be a rogue, but only if his race is a half-giant.

Session two starts, Tazzlenooth and Gronk are at their own table drinking daiquiris.  The narrator remarks, "All of a sudden, the tavern goes dark.  Tazzlenooth and Gronk look behind them.  They see the shape of a half giant blocking the light from the chandelier candelabra behind them.  Jose, please introduce your character."

Amy, Isha, and Jose continue the campaign for another 42 sessions!  The campaign concludes with an epic battle on the caldera of a volcano against a minor demon lord.  The players accomplish their quest -- which spanned 5 acts, split among the sessions.  The characters not only gained a lot of loot, skills, and experience, but they created a rich lore around their characters and the world, which was automatically weaved into the campaign.  In fact, we find out that the main baddie had a history with Gronk, and that detail was explored since session 12.

Reflecting on the campaign, the players remark how liberating the campaign was.  The world felt open, not a tour with bumpers and a DM forcing scenarios.  They were able to put their mark on the world, and that affected the overall story.  Better yet, the whole experience generated a number of amazing artifacts - images, characters, even music!  Amy is a nerd and is thinking about turning the story into a webcomic. She's excited because the entire adventure is exceptionally-well documented, and she's even able to use the app to ask questions about previous sessions without having to comb through transcripts.

## Decisions these chairs settled

### From the builder's chair

- **Local is the default environment**: an embedded node on SQLite, also the
  project's npm registry. Remote environments are added by name; the setup
  decides how many and what they are called. No composition between them.
  "Local" means the watcher's node, whose revisions are disposable. A node
  that runs an app for real on the same laptop (`arborclaw.md`) is a
  separate environment, added by name like any remote one.
- **Three kinds of settings, one home each.** Defaults travel with the bundle
  in `arbor.yaml` and are what a new environment starts from. Environment
  values (provider, keys, which model is which role) live on the node, set
  once per environment, never in the repo, never promoted; the deploy's
  requirements check names what is missing. Overrides are what an operator
  tunes in place; they survive deploys and `arbor pull` turns them into
  defaults.
- **Capabilities are code** (`uses` in the bundle), not a CLI mutation of a
  server.
- **Versions.** Bundles are semver from `package.json`, global, promoted by
  reference. Revisions are monotonic per environment: a bundle plus that
  environment's settings. Labels are movable names on revisions; `release` is
  the verb that moves one. An ingress targets a label, a revision, or a split
  across them. The npm package's version is the bundle's.
- **URLs name the thing**: `?revision=12` or `?label=latest`, never `?v=`.
- **The app's front door is at `/v1` by default.** The mount point is
  configurable for anyone who extends Arbor, but extension is no longer the
  default pattern.
- **The CLI ships the docs** (`arbor docs`), for people and for agentic
  coders alike.

### From the operator's chair

- **The operator's spine is cost, actor, session, conversation, fork,
  compare.** Settings are reached from a session the operator is looking at,
  not the other way round. The console is organized around sessions and
  spend; versions and settings are a side panel.
- **Cost rolls up by actor.** Today the fleet's stats group by app, revision
  and gateway, and per-actor spend exists only inside one session's meter.
  "The narrator averages 40% of a session" needs the actor as a grouping.
- **The actor is the operator's lens.** Jim reaches for the narrator, not
  the ledger. A session's front page is the topology with flow on the
  edges and spend and state on the nodes; a node opens into the actor's
  state, its conversation and its slice of the ledger.
- **A per-actor model override.** A model is an environment value mapped by
  role, and the narrator shares its role with other actors. The operator
  needs to say "the narrator runs on this model" without a code change: an
  override keyed by actor, finer than the role.
- **Fork in production, isolated.** Fork exists and leaves the player's
  message unprocessed for the fork to handle, which is what the story
  relies on. But it is development-mode only, and it runs the origin's
  revision. Two additions: a fork may name a revision or a label (admitted
  when the declaration diff says the actors still match), and a fork taken
  in production is a trial session, kept out of the live pool and archived
  when it ends.
- **Compare is a view.** The origin and the fork, side by side from the
  fork point, with each side's spend. The replay harness gives the free
  version of this when the model's answers are served from the record; here
  both sides answered live.
- **A trial is a set of forks** with the variant each ran and a judge's
  scores, hidden from the everyday session list. Variants are revisions
  under a trial label. The tuner that proposes variants and the fitness
  function is an Arbor app, like the drafter.
- **The story ends at release, not at "revision created".** The tuned
  revision goes out on a split, ten percent of new sessions first, and
  `latest` moves when the numbers hold. That is the ingress split the
  catalog already has, on the screen where the operator is.

### From the participant's chair

- **The player never sees Arbor.** The whole chair is the website's own UI
  on the client SDK: voice, audio tracks, dice, the close view, credits.
  What the follow stream must carry is therefore settled by this story:
  replies addressed to one participant, client tool requests, artifact
  changes, participant status changes, and spend.
- **The campaign is a partition.** A partition is an immutable key grouping
  an app's sessions, and the modules already scope notes and artifact kinds
  to it. Character sheets, lore, the chronicle and the party's state live at
  partition scope; each evening of play is one session; the campaign spans
  forty-four of them.
- **Credits are the product's.** The website owns the balance and sets each
  session's budget from it; the close view reads the session's meter. A
  partition-level meter is a candidate only if a second app wants one.
- **Turn-taking is the app's and the prompt's.** Arbor gives a reply
  addressed to one participant (entry bindings per participant exist) and
  the client shows whose turn it is. No kernel notion of a turn order.
- **Dice are a client tool** the player's UI answers, or a typed result when
  the dice are real; the narrator's own rolls draw on the injected random.
- **Images and music are artifacts.** The module stores bytes with a mime,
  so media kinds need no new storage; generating them is a tool doing
  external work.
- **"Checking out" is a participant status**: a message kind or client
  event the actors read, beside the join and leave events that exist.
- **A root may end its own session.** "Finish the scene, then end" is the
  completion gap the other use cases found too, and the decision is that
  the narrator closes the session from inside its final turn, rather than
  every app's backend watching for a wrap-up reply and calling close. The
  ability is declared on the actor's definition, off by default and for
  roots only, so the sheet and the contract show it and an agent sees the
  tool only when its author granted it. The
  "checking out" status itself is only a message kind the app defines.
  Pause is the session idling for a week, which the lifetime and idle
  clocks must allow, or a close with a chronicle and a next session that
  starts from partition memory.
- **The close view is an artifact** the narrator writes at wrap-up: summary,
  experience, loot, objectives, the hook. The client renders it through the
  generated types; the credits line comes from the meter.
- **"Ask about previous sessions" is recall and search at partition scope**:
  memory across sessions and the artifacts module's search over the
  chronicles. Archives are not searched, and need not be if every session
  leaves a chronicle.
- **Jose joins through an invite** from the directory and is a participant
  of the next session; nothing new.
