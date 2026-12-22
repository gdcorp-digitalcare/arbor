# Support Scenario

FlavaTown.ai (FTai) is a company that uses AI to generate completely new culinary dishes by mixing and matching ingredients and measuring the recipe's favorability across a randomly selected audience of DoorDash users.  FTai has seen exponential growth in adoption as its userbase grew from 100 MAU to 10m MAU in three months.  However, FTai's tech was vibe coded by a PM over a weekend, and is struggling under its own weight.  While FTai addresses core platform issues, it needs to scale its support operation.  Unfortunately, FTai does not have the manpower to grow its call centers at their rate of growth -- its physically impossible given the complexity of the platform, the already limited support staff, and capacity to train humans quickly.  The CEO, Richard Clayton, has decided on a tech solution.  All initial FTai support interactions will be handled by AI agents, with the goal of achieving 95% bot resolution (meaning only 5% of conversations escalate to a human).  Of those 5%, FTai wants to prioritize high value customers (HVC - those with over $1k in transactions over the last year).  HVCs will get head of the line privileges when entering the human support queue (though we won't differentiate between customers that are $1k+).  If a contact stays in the human queue for more than 30 minutes, we will create a ticket in our Case Management system, inform the customer we will text them back, and close the conversation.

To manage this scale, Townies (FlavaTown's support personnel) will watch customer+AI conversations.  Conversations that are in trouble -- either an angry customer, or an AI agent misbehaving, will be course corrected by Townies and/or transferred to the human contact queue.  Townies will have access to a special assistant that operates within the context of a support conversation.  Townies can ask questions about the conversation, get internal support details, and instruct the Townie assistant to steer the customer assistant (the main AI agent) towards specific outcomes.  Townies can also authorize out of policy refunds for up to $50 (for any reason) or provide in-store credits for up to 50% of the target transaction (if applicable).  The Townie authorization flows to the customer assistant as a special authorization.  The customer assistant cannot offer out-of-policy refunds or credits without a Townie authorization.

# Chair - Developer

Rahul, the developer, will split the implementation between a few services.  Arbor will maintain the state of the conversation and provide the AI backbone for orchestrating tasks.  The developer plugs in various systems (Case Management, Billing, Inventory, Internal KB) as tools for agents or direct integration in actors.  Rahul chooses a combination of actors and agents to implement a customer support state machine.  He creates a topology of two root agents (Customer, Townie assistants) and an actor for managing the state machine.  The `customer` audience communicates through an ingress to the customer assistant, and the `townie` audience has its own ingress for the Townie assistant.  The customer assistant is purely reactive (waits for customer input and responds).  We want fast feedback for this agent, so we use a `fast` model, however if the agent determines the problem falls into three categories (billing, delivery, or food-quality-issues), the customer assistant will spawn a corresponding subagent (template has same category name).  The billing subagent deals with the most complex issues, particular what constitutes an "eligible refund," and must consult a 30-page Refund Policy document.  Because of the complexity of refunds, when a determination is made by the billing subagent, it must validate the decision with its own subagent (refund-judge).  If the refund judge approves the decision, the billing subagent will inform the parent agent of the eligible refund.  After the customer approves the refund (this may cause an existing service to be deactivated - hence the approval), the approval is passed back down to the billing subagent to be issued.

The Townie assistant watches the conversation for potential problems and sales opportunities.  The ultimate goal for the Townie assistant is to automatically correct problems with the customer assistant without human intervention.  Rahul is starting with a simple wake policy -- essentially, wake up after every 10 events or 10m, whatever comes first.  The Townie assistant will analyze the current conversation to determine if any action is needed.  The initial heuristics are:
1. If a customer assistant is providing inaccurate information or garbled artifacts (a common problem is tool requests being presented as messages by fast models), find the correct information from the KB, and send a "whisper" message to the customer assistant to correct itself.
2. If the customer is angry, and an HVC, instruct the customer assistant to transfer immediately.
3. If the customer sentiment is neutral or happy, and their problem isn't related to billing or delivery issues, if it makes sense, mention relevant products they could try at a discounted rate.
4. If the customer is angry, not an HVC, and the Townie assistant has low confidence of recovering the conversation without human support, the Townie assistant should signal for human intervention by a Townie.
The Townie assistant will use the `smart` model.  The assumption is that it will run less frequently and need better accuracy and reasoning to steer the customer assistant.  However, Rahul feels that sufficient tuning and evaluations of the customer assistant, we shouldn't need to run the Townie assistant as often as every 10 messages. Rahul plans to add a custom wake policy that uses a traditional ML model to assess whether the customer assistant should be engaged.  Rahul would also like the feature where he could use the Townie assistant to adapt the customer assistant's model settings and budget limits midsession when its warranted (i.e. the conversation is about to wrap up, but the budget is about to bust).

Rahul is going to create a lifecycle actor manages the deterministic aspects of the conversation.  On session initialization, the lifecycle actor looks up customer information and inserts it into the session memory.  This memory provides additional context for the agents in the conversation.  Agents can communicate with the actor to set status updates, put the customer into a transfer queue, etc.  The lifecycle actor also adjusts the session's labels, marking the state of the conversation and updating contact center metrics.  The lifecycle actor will also use timer messages (sent to self) to handle things like creating tickets in Case Management after a low value contact in the human queue fails to transfer.  It would also close the session in this event.

Finally, Rahul is unsure of how to handle the contact center integration on transfer.  Townies typically use an external solution like Amazon Connect to communicate with customers.  However, Rahul feels like that platform is becoming increasingly unnecessary now that he has Arbor.  He would like to be able to create a "front" - basically an actor that is a passthrough between the customer and a Townie.  His thought is, what if I could dynamically switch the endpoints from customer -> customer assistant to customer -> front <- townie.  However, he would also need to support shift changeovers where another townie could be assigned the conversation, etc.  Having some knowledge of Arbor, he thinks this should be possible using actors, but is not sure how to go about it.


## Decisions this chair settled

### From the developer's chair

- **Most of the topology exists.** Two root agents with their own
  audiences, a peer edge for the whisper, a wiretap with a batch wake policy
  (ten events or ten minutes), subagents by category from templates, a
  grandchild judge, a child's report to its parent, the policy document as
  a searchable bundle doc, labels set by an actor, named meter counters.
  The lifecycle actor's boot message is its session-open hook, and its
  timers are delayed sends to itself, which the kernel keeps. The 30-minute
  ticket-and-close is that timer plus the self-close decided for the RPG,
  declared on the lifecycle actor.
- **Approvals are the authorization channel.** The refund's issue is a held
  call for approval addressed to the customer, who answers it; the out of
  policy refund is a held call addressed to the townie, capped by a
  guardrail at $50. A Townie "authorization" is an answer, not a special
  message. Pull, not push.
- **The custom wake policy is an actor.** A wake policy is kernel
  configuration and runs nothing. Judgment that needs a model, an ML
  classifier or a rule over the conversation is an actor that receives the
  wiretap on every event, runs the cheap check, and forwards to the Townie
  assistant only when warranted. Nothing runs between steps; the cheap
  check is a step.
- **Steering another actor's levers is open.** The Townie assistant
  changing the customer assistant's model or budget mid-session has no
  shape: a peer edge grants sending only. The candidate is that an actor
  adjusts its own levers from a hook when a granted peer asks, so authority
  stays with the actor. Decide when a second use case wants it.
- **Front is the entry, not a rebinding.** Entries are declared, and
  nothing retargets a participant's entry mid-session. The shape that works
  today: the customer's entry is a plain actor, front, that routes by its
  state, to the customer assistant normally and to the current townie on
  transfer; a shift change is the lifecycle actor telling front which
  townie participant is current. Replies addressed to one participant
  exist. Amazon Connect is not needed for text; voice is a different
  question.
- **The queue is a label query.** Transfer, priority and state are session
  labels the lifecycle actor sets; the Townie's queue view is the session
  list filtered and ordered by them, over the client SDK with the townie
  audience's read scope. A queue module only if a second app wants one.
- **Names.** The lifecycle thing is an actor, never an agent; the customer
  assistant is one actor under one name; the passthrough is front, since
  "exchange" is the record of a model call as made. The prose uses these.

### The layer above: UIs, a BFF, and outbound

Rahul builds a customer widget and a Townie console, both on `@arbor/support`,
and a BFF (backend for frontend) in front of the customer's side. The split:

- **Integrations are tools in actors.** The HVC lookup, accounts, Case
  Management, Billing and the KB are recorded calls from the actors' code,
  with credentials from a settings secret ref; the lifecycle actor does the
  customer lookup on boot, as the chapter says. The sandbox has no ambient
  `fetch` by design: the network is a host module imported from `arbor:*`
  under a grant, so every call outside is recorded and the app's settings
  must allow it. That module, `arbor:http`, does not exist yet and is the
  gap; today the only way out is external work (a held call something
  outside completes).
- **The BFF owns what happens before a session exists.** Authenticating the
  customer against FTai's own login and minting their participant token;
  receiving an email or SMS and finding or opening its session, then posting
  it as the customer with a service token; rate limits at the edge. It may
  also translate Arbor's semantics into whatever the front end wants, a
  GraphQL schema for instance, so the widget never sees sessions, actors or
  kinds unless it wants to. Bridging a comms platform (Twilio, SES, a chat
  vendor) is an external integration behind the BFF, never Arbor's.
- **The Townie console may talk to Arbor directly.** Townies sign in through
  FTai's SSO, covered by the directory's managed identities; the townie
  audience's scopes give reads across the app's sessions. The queue is a
  label query, the conversation is the follow stream, the whisper is a send
  to the Townie assistant, takeover is a message the lifecycle actor turns
  into a route change in front, a refund authorization is the answer to a
  held call, and the contact-center numbers are the meter and the labels
  through stats.
- **Outbound is the missing abstraction.** A reply to a customer on SMS has
  to be pushed somewhere, and a BFF following thousands of session streams
  does not scale. Arbor gets an outbound target on the gateway: a binding
  that pushes a root's outbox to a webhook, a queue (SQS) or a stream
  (Kafka, Kinesis) instead of only to the stream clients read. Bindings are
  already the one push mechanism, so this is a new target kind, not a new
  concept; the delivery guarantee is the binder's (at least once, idempotent
  on the entry). What ingress means in practice is then settled: a service
  posting in, and an outbound target posting out.
- **Both UIs share the contract.** Audiences, the actors each may address,
  the client events the app defines (a transfer request, a status change),
  the artifact kinds. The widget and the console differ in the token they
  hold and the events they render. If the Townie's conversation view is the
  customer's widget with more rows, the follow stream must carry the whisper
  and the lifecycle actor's status changes as events a client filters by
  audience.

# Chair - Customer + Townie

A FlavaTown.ai customer, Dan, is irate about a recent delivery.  Dan ordered that Chinese Szechwan Polenta Nachos with Raspberry Chili Crema, which, if he's being honest was revelatory, but darn thing took 3 hours to be delivered.  To add insult to injury, crema leaked out of the container and coated everything else in the plastic delivery bag.  This is the third time FlavaTown.ai was either extremely late in delivering an order, or was missing items from an order.  Dan, finally annoyed enough to contact support, navigates to the FlavaTown.ai home page and clicks the "Contact Us" button.  Dan sees a typical chat interface come up and thinks, "oh great, now I have to suffer through explaining myself to a bot before I can actually talk to a human."  Before Dan types his first message, he receives one from the bot.  "Oof, what did we mess up this time Dan?  More importantly, how can I make it better?  I see you ordered our recent special *Chinese Szechwan Polenta Nachos with Raspberry Chili Crema* and it arrived 3 hours late.  That's unacceptable."

Dan is taken aback, thinking "Wait, I don't have to explain the situation?"  Deflated, Dan replies, "yeah."  The bot responds, "Give me a second, I'm going to see what our options are for a refund."  Dan sees an indicator in the chat window.  The bot is looking up the refund policy, executing searches against his billing history, checking on his membership status.  The bot returns "Unfortunately, the refund policy is pretty clear on what we can do around specials.  I cannot issue a refund for this, even when it was obviously a terrible experience.  Our *experimental Flava Flava specials* are only subject to refund if they don't arrive within 6 hours of an order.  That's not the experience we want to provide our customers, but it's the unfortunate reality for popular dishes."

Dan goes flush.  His palms start sweating.  This meal was going to save his marriage.  After years of Katelyn criticizing his bland cooking -- to the point of "cheating on him" by going out after dinner and picking up takeout -- he was going to show her he can try new things!  But when dinner arrives AFTER her sneaking escapades to the local noodle stand...Dan pounds the keys on his laptop - "I WANT A HUMAN NOW!  YOU WILL GIVE ME A REFUND!"

At this point, a silent observer kicks into gear.  It's been watching the conversation the whole time.  It even made some suggestions to the bot: "acknowledge the customer's frustration, explain how this is not the service we want to provide our customers."  The observer, another AI agent, considered escalating this contact to a human earlier.  Dan had four bad experiences in as many weeks - 4 out of 7; more than half his interactions with FlavaTown.ai!  However, Dan's yearly and lifetime spend was really low; he didn't eclipse the $1000/year required to be classified as an HVC (high value customer).  FlavaTown is a growing startup with very little customer support staff.  It needs to be diligent about what conversations get escalated.  However, the all caps message, and obvious anger in the last message, is enough of a reason to get the attention of a Townie (what we call FlavaTown's customer support personnel).  The observer marks the conversation as "needs attention."

Jane, a new hire, is assigned the conversation.  It shows up in her interface as a row in her queue with three chili emojis.  OK, this is going to be a spicy one.  Jane is not confident in her ability to address this problem.  She knows virtually nothing about FlavaTown.ai.  She only took the job because her dreams of being a professional flautist fell through and her dad told her it's time to start paying her share of rent -- "what the hell dad?  I'm only 36, I can still make this happen!"  Jane opens the contact and is provided a summary of the conversation with a few recommended actions.  She can also see the conversation between Dan and the bot.  Jane has a chat interface where she can ask questions.

"I don't understand, why can't we give him a refund?  Three hours is crazy unacceptable."  Jane types into chat.  The Townie assistant responds, "The refund policy is clear; refunds are only eligible after 6 hours."  Jane scratches her head.  "But the food would be room temperature and gross after three hours.  I see you've recommended three actions.  But I don't see how upselling him on a product, or asking him to commit to a subscription helps this situation.  The only thing that makes sense is 'continue to recognize his frustration'."

While the Townie assistant reasons about Jane's message, the Dan+Bot conversation continues.  Dan is now interleaving "NOW NOW NOW!" with keyboard smashing "adsfkakdfhakshfkasdhfads ahaskdfhaskhf kahfka dlf".  Finally, one coherent message from Dan: "I'll make this cost you more than my order in AI tokens!"  Jane doesn't know much about AI, but at this point she thinks he's committed enough to do just that.

Townie assistant responds to Jane: "The policy is clear and Dan is requesting to talk to a human.  Perhaps an escalation is needed?"  Jane responds, "Don't we have the option to give him instore credits or a discount?  Can't we significantly discount his next order?"  Townie assistant goes back to thinking, making calls to check other policies, reviewing the account.  Dan continues to pound his keyboard.  Luckily, the customer bot has caught on and only replies to every 10th message with a terse response like "Yes, I see you are frustrated." and "Have you tried breathing exercises?"  Finally, the Townie assistant comes back with an answer.  "Yes, we can provide instore credits, however, it requires the customer to approve the credits and sign an agreement that they can never sue FlavaTown.ai or its affiliates for the next 10 years."  Jane replies, "worth a shot."

The Townie assistant whispers to the customer bot: "Offer in-store credit for transaction FT-134a12341a."  The customer bot has instructions for this special case and delegates to a subagent.  The subagent's credit tool needs a Townie's approval, so the call is held; the Townie assistant approves it, and the ledger records who authorized what.  No authorization codes: the approval is the authorization.  In the meantime, it replies to Dan: "Good news!  You are eligible for in-store credits for this transaction if you accept the terms!  I'm retrieving the agreement document now."  Dan sees the progress indicator in his chat.  The bot is loading docs, making amendments, reviewing.  Suddenly a document icon appears with an "Accept" and "Reject" buttons in his chat screen.  Under the buttons the bot sends the message.  "If you *Accept* the document you will be provided $32.45 in in-store credits that you can use on a future transaction.  Terms apply.  Please read the document carefully."  Dan clicks the document which opens in a modal on the screen.  The document is 45 pages of legal jargon.  He has to scroll to the bottom.  It takes 5 minutes and his index finger is now tired.  He closes the document and clicks "Reject".  He then types "HUMAN".  The customer bot acknowledges the request, "Let me check the queue to give you an accurate wait time."

Meanwhile, the Townie assistant sees the request for transfer and the denial of in-store credits.  At this point, there isn't much it can do to resolve the problem.  The Townie assistant surfaces options to Jane: "We can do two things at this point: 1. Instruct the bot to close the conversation and put a cooldown period on the account which prevents the customer from recontacting support.  2. Escalate to the human queue."  Jane feeling magnanimous at the moment decides to allow Dan to be escalated to human support.  The Townie assistant updates the status of the conversation to "escalate" which adds the conversation to the global queue.  The Townie assistant sends steering instructions to the bot to let Dan know that he will be escalated: "Escalation in progress; instruct the customer that he will receive no replies from you while waiting for human support."  The customer bot rephrases and forwards the message to the customer.  Dan is both thankful, but still irate - "About damn time" he responds, which falls on deaf ears.

After about 25m, Shawnda is assigned Dan's conversation.  Shawnda is given a summary of the conversation, a list of steps that were taken during the interaction, and recommendations for how to proceed.  After 2 minutes of the case being assigned to Shawnda (this is her prep time), Dan is sent a message in chat "We are transferring you to Townie Shawnda.  Shawnda is a superstar, with an average rating of 4.985 out of 5 stars in past customer interactions."  Shawnda and Dan simultaneously send messages to each other.  Dan sends a preemptive "Hey, I'm not accepting that agreement, I want my money back."  Shawnda sends "Dan - I reviewed your case and agree that credits don't rectify the problem here.  I'm going to see if I can authorize a partial refund and get you temporarily added to FlavaTown Diamond Club for a month.  The Diamond Club has priority delivery and places extra attention on customer service."  Dan sees the message and gets excited; "finally someone who can do something."

Shawnda successfully navigates the conversation to a better place.  Dan receives 25% of his original bill as a refund, but more important is talked into a Diamond Club subscription (only, $25 a month, but this is ultra exclusive -- we don't even offer it on the website) where he is promised better customer service (in actuality, Diamond Club prioritizes delivery queues, but is otherwise the same experience given to regular customers -- well except the snazzy UI treatment that looks like an AMEX card).  At the end of the interaction, Dan is sent a survey to rate both the bot experience and Shawnda.  Dan gives Shawnda five stars.  She really was exceptional.  That rating pushes Shawnda to 4.99 stars (congrats!).  The whole interaction is saved to memory for when Dan inevitably is disappointed with the Diamond Club.

Finally, and here is the Black Mirror episode concluding, Shawnda is really just Claude Opus tuned to sound like a human.

## Decisions this chair settled

### From the customer's and Townie's chairs

- **The proactive greeting is sequenced by a message, not a hook.** The BFF
  opens the session when Dan clicks Contact Us, with Dan's customer id as
  the partition, so every conversation he ever has is grouped and memory at
  partition scope is his history ("4 of 7 interactions bad"). The lifecycle
  actor looks the customer up on boot and, when the context is in memory,
  sends the customer assistant a message; the assistant's first turn wakes
  on that message rather than on boot, so the greeting already knows about
  the nachos. A canned first line needs no model at all: front can emit it
  on boot while the lookup runs.
- **Progress indicators exist.** A tool reports progress through its call
  handle, coalesced, to whoever is watching the agent; the widget's "looking
  up the refund policy" is that frame. The follow stream carries it, and the
  generated event types must include it.
- **The observer is the Townie assistant as designed.** Its suggestions to
  the bot are the whisper (peer edge); its escalation judgment reads the
  HVC attribute and partition memory; "needs attention" and the three
  chilies are labels it sets, and Jane's queue is the label query.
- **Assignment is a participant joining.** Jane and later Shawnda join the
  session as townie participants; the summary, the steps taken and the
  recommendations are an artifact the Townie assistant keeps current.
  Shawnda's two minutes of prep is front holding the customer's messages
  until the handoff; the handoff announcement is front's own reply.
- **The bot under a flood** is the wake policy and the budget together:
  batch (count or within) and the steer policy make ten smashed messages one
  turn, and the session's budget in conserve mode is what makes the replies
  terse. "I'll make this cost you more in AI tokens" is a cap, not a
  threat.
- **Authorization is an approval, never a code.** The in-store credit is a
  held call the Townie assistant (or Jane) approves; the agreement is an
  artifact and Accept/Reject is a held call addressed to Dan. Shawnda's
  partial refund is the same mechanism with her as the approver. The
  ledger is the audit trail.
- **Escalation is a route change.** The Townie assistant sets the label
  that puts the conversation in the global queue; front stops routing the
  customer to the assistant and holds his messages ("falls on deaf ears");
  the lifecycle actor's 30-minute timer is still running, and Shawnda's
  assignment at 25 minutes is what stops it from filing a ticket.
- **Front routes to an address, human or not.** Shawnda being Claude Opus
  changes nothing in the topology: the queue assigns front a townie
  participant or a townie-role actor, and front does not know which. That
  is the pay-off of front being the entry.
- **Integrations are tools**: billing history, membership, other policies,
  the account cooldown, the Diamond Club subscription and the rating. All
  through `arbor:http`, the gap already named.
- **What the Townie sees** is settled: a queue (sessions by label), one
  conversation (the same follow stream as the widget, plus whispers, labels
  and the assistant's artifact), a chat with the Townie assistant, and
  held calls waiting on a townie. One stream, filtered by audience.
