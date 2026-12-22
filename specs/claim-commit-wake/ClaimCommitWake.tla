-------------------------- MODULE ClaimCommitWake --------------------------
(***************************************************************************)
(* The Arbor kernel's claim, commit and wake protocol (roadmap ST-19).     *)
(*                                                                         *)
(* Written from the code of origin/store-fixes (see README.md for the      *)
(* commit and the action table). Each action names the function or        *)
(* procedure it models. Scope: claims and leases with epoch fencing, the   *)
(* step commit, renewals and the node-side lapse, evict and work notices,  *)
(* the poll, the watchdog's abort, and the faults the stores model (a node *)
(* crash, a lease running out, a commit applied with its reply lost, a     *)
(* commit that applies nothing, a dropped notice, a post retried). Not the *)
(* modules, the loop, the catalog, bindings, the meter or the SQL.         *)
(*                                                                         *)
(* Time is discrete. rt is real time and also the coordination store's own *)
(* clock (StoreNow). Node n's clock reads rt + off[n]: a constant offset,  *)
(* no drift. Every store call takes `now` from its caller's clock          *)
(* (claim_agent, renew_leases, commit_step all take p_now), so a lease's   *)
(* end is written by its holder's clock and judged by a claimant's.        *)
(***************************************************************************)
EXTENDS Integers, FiniteSets, TLC

CONSTANTS
    Nodes,            \* node ids
    A1, A2,           \* two actors; A1 may send to A2 and sets itself a timer
    NoNode,           \* the lease holder of an actor nobody holds
    TTL,              \* Config.LeaseTTL, in ticks (a multiple of 24 keeps every fraction exact)
    MaxTime,          \* bound on real time
    Offsets,          \* the set of clock offsets [Nodes -> Int] a run starts from
    ReadAtStart,      \* subset of BOOLEAN: whether a node has measured its offset at the start
    SkewCapDiv,       \* skewCap = TTL / SkewCapDiv (8 as read; 24 the coordinator's cure, 2026-12-13)
    LateMax,          \* how late a renewal tick may fire past its timer (guess 3)
    CancelLate,       \* how late the rest of a tick (the verdict's cancel) may land past the call's deadline (guess 3)
    MeasureErr,       \* E: each reading of a node's offset is off by up to E ticks either way (guess 1)
    StepMax,          \* J: a node's clock may step once by up to J ticks either way (guess 2)
    MeasureWorst,     \* TRUE: each reading takes the smallest skew the error allows (README: a sound reduction for NoTwoInTurn)
    MaxEpoch,         \* bound on any actor's epoch
    Posts,            \* subset of {"p1","p2"}: the outside posts made
    TimerOn,          \* whether A1 may set (and withdraw) its timer "t"
    SendOn,           \* whether A1 may send "x" to A2
    TimerDelay,       \* how far ahead the timer is dated
    MaxCrashes,       \* node crashes per node
    MaxLostReplies,   \* commits applied with their reply lost (FailCommitAfterApply)
    MaxFailedCommits, \* commits that apply nothing (FailNextCommit)
    MaxDropped,       \* work notices lost (DropWorkNotices)
    MaxPostRetries,   \* posts whose reply was lost and that are retried under the same id
    WatchdogOn,       \* whether the watchdog may abort a turn
    PostBy            \* posts are made at real times 0..PostBy (a bound, not a rule)

Actors == {A1, A2}
MsgIds == {"p1", "p2", "x", "t"}

\* Who each message is to and from (the model's fixed messages).
To(m)   == CASE m = "p1" -> A1 [] m = "p2" -> A2 [] m = "x" -> A2 [] m = "t" -> A1
From(m) == CASE m = "p1" -> "outside" [] m = "p2" -> "outside" [] m = "x" -> A1 [] m = "t" -> A1

\* The lease arithmetic, runtime/leases.go and runtime/clock.go.
Interval     == TTL \div 3   \* the renewal tick (leases: interval := LeaseTTL/3)
Margin       == TTL \div 6   \* lapseMargin
CallDeadline == TTL \div 12  \* renewCallDeadline
SkewCap      == TTL \div SkewCapDiv  \* skewCap: T/8 on store-fixes (0a32d2b4), T/24 in the cure

Abs(x) == IF x < 0 THEN -x ELSE x
Min(x, y) == IF x < y THEN x ELSE y
Max(S) == CHOOSE x \in S : \A y \in S : y <= x

NoRes == [st |-> "none", ep |-> 0, proven |-> 0, step |-> 0, batch |-> {}, lr |-> FALSE]

VARIABLES
    rt,          \* real time = the store's clock
    off,         \* [Nodes -> Int]: node clock offset
    \* --- the coordination store (domain.Claims, Steps, Inbox) ---
    epoch,       \* [Actors -> Nat]
    holder,      \* [Actors -> Nodes \cup {NoNode}]
    exp,         \* [Actors -> Int]: lease_expires_at; -1 for none
    stepRows,    \* [Actors -> SUBSET [ep, st, fin]]: turn_step rows
    msg,         \* [MsgIds -> [st, at, ep]]: the inbox rows
    \* --- the nodes (runtime.Node) ---
    res,         \* [Nodes -> [Actors -> resident]]
    tick,        \* [Nodes -> [ph, next, now]]: the leases loop's renewal tick
    clockRead,   \* [Nodes -> BOOLEAN]: compareClock has measured the offset
    msk,         \* [Nodes -> 0..SkewCap]: skewLocked as of compareClock's last reading (guess 1)
    stepped,     \* [Nodes -> BOOLEAN]: the node's clock has stepped (guess 2)
    notices,     \* set of <<node, actor>>: work notices in a node's watch
    evicts,      \* [Nodes -> [Actors -> epoch]]: the newest evict notice in a node's watch (0: none)
    \* --- fault budgets ---
    crashes, lostReplies, failedCommits, dropped, postRetries,
    \* --- ghosts, for the invariants ---
    consumeCount, \* [MsgIds -> Nat]: times the store marked a message consumed
    inserts,      \* [MsgIds -> Nat]: rows the store inserted under that id
    committer,    \* [Actors -> [1..MaxEpoch -> node]]: who committed at each epoch
    twoNodes,     \* two nodes committed at one epoch of an actor
    dupStep,      \* an (epoch, step) of an actor committed twice
    badCommit,    \* a commit applied by a node whose lease was not live by its own clock
    retryApplied, \* a commit at the same (epoch, step) applied after one already applied
    oddRefusal,   \* the store refused a commit for a reason other than a stale epoch
    wdEp          \* the epoch at which "t" was withdrawn (0: not withdrawn)

store == <<epoch, holder, exp, stepRows, msg>>
node == <<res, tick, clockRead, notices, evicts>>
budget == <<crashes, lostReplies, failedCommits, dropped, postRetries>>
ghost == <<consumeCount, inserts, committer, twoNodes, dupStep, badCommit, retryApplied, oddRefusal, wdEp>>
clockv == <<msk, stepped>>
vars == <<rt, off, store, node, budget, ghost, clockv>>

Clk(n) == rt + off[n]

\* skewLocked: the measured offset's size, capped, zero before any read.
Skew(n) == IF clockRead[n] THEN msk[n] ELSE 0

\* what a reading of n's offset may make skewLocked: the true offset, off by up
\* to MeasureErr either way, its size capped; with MeasureWorst only the
\* smallest (a smaller widening only ever gives a resident up later)
Readings(n) ==
    IF MeasureWorst THEN {Min(Max({Abs(off[n]) - MeasureErr, 0}), SkewCap)}
    ELSE {Min(Abs(v), SkewCap) : v \in (off[n] - MeasureErr)..(off[n] + MeasureErr)}

StepChoices(n) == IF StepMax > 0 /\ ~stepped[n] THEN {0, -StepMax, StepMax} ELSE {0}

\* whether a reading can change anything (every clock agreeing, no error, no step: no)
ClockMatters == ~(\A k \in Nodes : off[k] = 0) \/ MeasureErr > 0 \/ StepMax > 0

\* domain.Agent.LeaseLive
LeaseLive(a, now) == holder[a] # NoNode /\ exp[a] > now

\* domain.Message.Due
Due(m, a, now) == To(m) = a /\ msg[m].st = "pending" /\ msg[m].at <= now
DueSet(a, now) == {m \in MsgIds : Due(m, a, now)}

\* the steps of epoch e; the last step number; whether it was final
RowsAt(a, e) == {r \in stepRows[a] : r.ep = e}
LastStep(a, e) == IF RowsAt(a, e) = {} THEN 0 ELSE Max({r.st : r \in RowsAt(a, e)})
FinalAt(a, e) == \E r \in RowsAt(a, e) : r.fin

\* openTurn / agent_open_turn: the actor's newest step is not final
Open(a) == stepRows[a] # {} /\
           LET e == Max({r.ep : r \in stepRows[a]}) IN ~FinalAt(a, e)

Live(r) == r.st # "none"

\* A broadcast work notice (notifyWork / _notify_work): to every node's watch.
Raise(a) == {<<k, a>> : k \in Nodes}

-----------------------------------------------------------------------------
Init ==
    /\ rt = 0
    /\ off \in Offsets
    /\ epoch = [a \in Actors |-> 0]
    /\ holder = [a \in Actors |-> NoNode]
    /\ exp = [a \in Actors |-> -1]
    /\ stepRows = [a \in Actors |-> {}]
    /\ msg = [m \in MsgIds |-> [st |-> "none", at |-> 0, ep |-> 0]]
    /\ res = [n \in Nodes |-> [a \in Actors |-> NoRes]]
    \* each node's renewal tick is at any phase of its interval
    /\ tick \in [Nodes -> [ph : {"wait"}, next : 1..Interval, now : {0}]]
    \* with every clock agreeing the reading changes nothing: kept FALSE
    /\ clockRead \in [Nodes -> IF ClockMatters THEN ReadAtStart ELSE {FALSE}]
    /\ \E f \in [Nodes -> 0..SkewCap] :
          /\ \A k \in Nodes : f[k] \in IF clockRead[k] THEN Readings(k) ELSE {0}
          /\ msk = f
    /\ stepped = [n \in Nodes |-> FALSE]
    /\ notices = {}
    /\ evicts = [n \in Nodes |-> [a \in Actors |-> 0]]
    /\ crashes = [n \in Nodes |-> 0]
    /\ lostReplies = 0 /\ failedCommits = 0 /\ dropped = 0 /\ postRetries = 0
    /\ consumeCount = [m \in MsgIds |-> 0]
    /\ inserts = [m \in MsgIds |-> 0]
    /\ committer = [a \in Actors |-> [e \in 1..MaxEpoch |-> NoNode]]
    /\ twoNodes = FALSE /\ dupStep = FALSE
    /\ badCommit = FALSE /\ retryApplied = FALSE /\ oddRefusal = FALSE
    /\ wdEp = 0

\* tick.next is relative to the node's clock at Init (rt = 0)
-----------------------------------------------------------------------------
(* Post: usecase PostMessage -> Inbox.InsertMessage (memory InsertMessage,  *)
(* Postgres insert_message). The id makes it idempotent; a due message      *)
(* raises a work notice to every node, unless the notice is lost.          *)
Post(m, n) ==
    /\ m \in Posts
    /\ rt <= PostBy
    /\ msg[m].st = "none"
    /\ msg' = [msg EXCEPT ![m] = [st |-> "pending", at |-> Clk(n), ep |-> 0]]
    /\ inserts' = [inserts EXCEPT ![m] = @ + 1]
    /\ \/ /\ notices' = notices \cup Raise(To(m))
          /\ UNCHANGED dropped
       \/ /\ dropped < MaxDropped          \* the notice is lost (DropWorkNotices)
          /\ dropped' = dropped + 1
          /\ UNCHANGED notices
    /\ UNCHANGED <<rt, off, epoch, holder, exp, stepRows, res, tick, clockRead, evicts,
                   crashes, lostReplies, failedCommits, postRetries,
                   consumeCount, committer, twoNodes, dupStep, badCommit, retryApplied, oddRefusal, wdEp>>

(* A post whose reply was lost, retried under the same id (K-63's class):  *)
(* InsertMessage finds the id and answers the stored row; nothing is added. *)
PostRetry(m) ==
    /\ msg[m].st # "none"
    /\ m \in Posts
    /\ postRetries < MaxPostRetries
    /\ postRetries' = postRetries + 1
    /\ UNCHANGED <<rt, off, store, node, crashes, lostReplies, failedCommits, dropped, ghost>>

-----------------------------------------------------------------------------
(* Claim: Claims.ClaimAgent / ClaimDue (memory claim(), Postgres            *)
(* claim_agent, claim_due_agents). via:                                    *)
(*  "notice":  dispatcher.go onNotice -> claimAfterLinger -> claimOne       *)
(*  "reclaim": turn.go nextTurn (a resident's next turn, same node)         *)
(*  "poll":    dispatcher.go poll -> ClaimDue; re-hosts a resident whose    *)
(*             lease lapsed here (lose(prev))                               *)
(* The store refuses a live lease held by another node; ClaimDue skips any  *)
(* live lease. A claim bumps the epoch, takes the lease to now + TTL, and   *)
(* notifies an evict when it took the lease from another node. The node    *)
(* registers the resident with proven = the claim's now and starts a turn  *)
(* over what was due at that now (the claim's Due batch).                  *)
Claim(n, a, via) ==
    LET now == Clk(n)
        r == res[n][a]
        due == DueSet(a, now)
        e == epoch[a] + 1
    IN
    /\ epoch[a] < MaxEpoch
    /\ (due # {} \/ Open(a))                       \* ShouldClaim / dueCandidates
    /\ CASE via = "notice"  -> <<n, a>> \in notices /\ r.st = "none"
         [] via = "reclaim" -> r.st = "held"
         [] via = "poll"    -> ~LeaseLive(a, now)   \* dueCandidates: !a.LeaseLive(now)
    /\ ~(LeaseLive(a, now) /\ holder[a] # n)        \* claim(): another's live lease
    /\ epoch' = [epoch EXCEPT ![a] = e]
    /\ holder' = [holder EXCEPT ![a] = n]
    /\ exp' = [exp EXCEPT ![a] = now + TTL]
    /\ evicts' = IF holder[a] \notin {NoNode, n}
                 THEN [k \in Nodes |-> IF k = n THEN evicts[k] ELSE [evicts[k] EXCEPT ![a] = e]]
                 ELSE evicts
    /\ res' = [res EXCEPT ![n][a] =
                 [st |-> "turn", ep |-> e, proven |-> now, step |-> 1, batch |-> due, lr |-> FALSE]]
    /\ notices' = IF via \in {"notice", "reclaim"} THEN notices \ {<<n, a>>} ELSE notices
    /\ UNCHANGED <<rt, off, stepRows, msg, tick, clockRead, budget, ghost>>

(* A notice that reaches a resident (onNotice: r.wake), or a linger that   *)
(* claims nothing (claimAfterLinger declines, the node is full): consumed. *)
NoticeTaken(n, a) ==
    /\ <<n, a>> \in notices
    /\ notices' = notices \ {<<n, a>>}
    /\ UNCHANGED <<rt, off, store, res, tick, clockRead, evicts, budget, ghost>>

-----------------------------------------------------------------------------
(* The step commit: turn.go runTurn -> build -> commit -> Steps.CommitStep  *)
(* (memory CommitStep, Postgres commit_step). The store checks, in order:  *)
(* the epoch (conflict.stale_epoch), the turn not already final            *)
(* (conflict.turn_final), the step number (conflict.step_order), every     *)
(* consumed message its own, pending and due (NotConsumable); then applies *)
(* atomically: consumed, the step row, withdrawn, sends, state.            *)
StoreAccepts(a, e, s, cons, now) ==
    /\ epoch[a] = e
    /\ ~FinalAt(a, e)
    /\ s = LastStep(a, e) + 1
    /\ \A m \in cons : To(m) = a /\ msg[m].st = "pending" /\ msg[m].at <= now

\* the store's state after applying a commit (sends: subset of {"x","t"};
\* wd: whether it withdraws "t")
Applied(a, e, s, n, cons, sends, wd, fin, now) ==
    /\ stepRows' = [stepRows EXCEPT ![a] = @ \cup {[ep |-> e, st |-> s, fin |-> fin]}]
    /\ LET afterCons == [m \in MsgIds |->
                           IF m \in cons THEN [msg[m] EXCEPT !.st = "consumed", !.ep = e]
                           ELSE msg[m]]
           \* withdraw: its own message to itself, pending; consumed or withdrawn already,
           \* or unknown: nothing (domain.CheckWithdrawal)
           afterWd == IF wd /\ afterCons["t"].st = "pending"
                      THEN [afterCons EXCEPT !["t"] = [@ EXCEPT !.st = "withdrawn", !.ep = e]]
                      ELSE afterCons
           afterX == IF "x" \in sends
                     THEN [afterWd EXCEPT !["x"] = [st |-> "pending", at |-> now, ep |-> 0]]
                     ELSE afterWd
           afterT == IF "t" \in sends
                     THEN [afterX EXCEPT !["t"] = [st |-> "pending", at |-> now + TimerDelay, ep |-> 0]]
                     ELSE afterX
       IN msg' = afterT
    /\ consumeCount' = [m \in MsgIds |-> IF m \in cons THEN consumeCount[m] + 1 ELSE consumeCount[m]]
    /\ inserts' = [m \in MsgIds |-> IF m \in sends THEN inserts[m] + 1 ELSE inserts[m]]
    /\ wdEp' = IF wd /\ msg["t"].st = "pending" /\ "t" \notin cons THEN e ELSE wdEp
    /\ committer' = [committer EXCEPT ![a][e] = n]
    /\ twoNodes' = (twoNodes \/ committer[a][e] \notin {NoNode, n})
    /\ dupStep' = (dupStep \/ \E r \in stepRows[a] : r.ep = e /\ r.st = s)
    \* the store fences by epoch only; the lease's liveness is the node's to prove
    /\ badCommit' = (badCommit \/ ~(holder[a] = n /\ exp[a] > now))

\* What the behavior may do in a step of actor a at step s.
Choices(a, s) ==
    [sends : IF a = A1
             THEN SUBSET ((IF SendOn /\ msg["x"].st = "none" THEN {"x"} ELSE {}) \cup
                          (IF TimerOn /\ msg["t"].st = "none" THEN {"t"} ELSE {}))
             ELSE {{}},
     wd : IF a = A1 /\ TimerOn /\ msg["t"].st # "none" THEN BOOLEAN ELSE {FALSE},
     fin : IF s = 1 THEN BOOLEAN ELSE {TRUE}]

(* outcome: "ok"; "lost": applied, reply lost (FailCommitAfterApply);      *)
(* "fail": applies nothing (FailNextCommit). On any error the node takes   *)
(* commitFailed's path: a stale epoch ends the turn (exit stale, forget:   *)
(* no release); anything else is a crash and goes to the marker.          *)
Commit(n, a, ch, outcome) ==
    LET r == res[n][a]
        now == Clk(n)
        cons == IF r.step = 1 THEN r.batch ELSE {}   \* step 1 consumes the claim's batch
        ok == StoreAccepts(a, r.ep, r.step, cons, now)
    IN
    /\ r.st = "turn"
    /\ CASE outcome = "ok"   -> TRUE
         [] outcome = "lost" -> lostReplies < MaxLostReplies
         [] outcome = "fail" -> failedCommits < MaxFailedCommits
    /\ lostReplies' = IF outcome = "lost" THEN lostReplies + 1 ELSE lostReplies
    /\ failedCommits' = IF outcome = "fail" THEN failedCommits + 1 ELSE failedCommits
    /\ IF outcome # "fail" /\ ok
       THEN /\ Applied(a, r.ep, r.step, n, cons, ch.sends, ch.wd, ch.fin, now)
            /\ notices' = notices \cup (IF "x" \in ch.sends THEN Raise(A2) ELSE {})
            /\ res' = [res EXCEPT ![n][a] =
                          CASE outcome = "lost" -> [r EXCEPT !.st = "crashing", !.lr = TRUE]
                            [] ch.fin            -> [r EXCEPT !.st = "held", !.batch = {}]
                            [] OTHER             -> [r EXCEPT !.step = r.step + 1]]
            /\ UNCHANGED <<epoch, holder, exp, retryApplied, oddRefusal>>
       ELSE /\ UNCHANGED <<stepRows, msg, consumeCount, inserts, wdEp, committer, twoNodes, dupStep, badCommit, notices>>
            /\ IF outcome = "fail" \/ epoch[a] # r.ep
               THEN UNCHANGED oddRefusal
               ELSE oddRefusal' = TRUE
            /\ res' = [res EXCEPT ![n][a] =
                          IF outcome # "fail" /\ epoch[a] # r.ep
                          THEN NoRes                                  \* exit stale: forget, no release
                          ELSE [r EXCEPT !.st = "crashing", !.lr = FALSE]]
            /\ UNCHANGED <<epoch, holder, exp, retryApplied>>
    /\ UNCHANGED <<rt, off, tick, clockRead, evicts, crashes, dropped, postRetries>>

(* The crash marker: turn.go commitFailed -> crashMarker -> marker: a      *)
(* non-final step at the same epoch and step number, consuming nothing.    *)
(* Then the turn ends crash; forget releases the lease (ReleaseLease at    *)
(* the epoch) unless the marker was fenced as stale. A resident lost        *)
(* meanwhile never gets here: Lose removed it (commitCtx: not tried).      *)
Marker(n, a) ==
    LET r == res[n][a]
        now == Clk(n)
        ok == StoreAccepts(a, r.ep, r.step, {}, now)
        stale == epoch[a] # r.ep
    IN
    /\ r.st = "crashing"
    /\ IF ok
       THEN /\ Applied(a, r.ep, r.step, n, {}, {}, FALSE, FALSE, now)
            /\ retryApplied' = (retryApplied \/ r.lr)
       ELSE UNCHANGED <<stepRows, msg, consumeCount, inserts, wdEp, committer, twoNodes, dupStep, badCommit, retryApplied>>
    \* release_lease: refused on a stale epoch
    /\ IF ~stale
       THEN /\ holder' = [holder EXCEPT ![a] = NoNode]
            /\ exp' = [exp EXCEPT ![a] = -1]
       ELSE UNCHANGED <<holder, exp>>
    /\ res' = [res EXCEPT ![n][a] = NoRes]
    /\ UNCHANGED <<rt, off, epoch, tick, clockRead, notices, evicts, budget, oddRefusal>>

(* The watchdog: watchdog.go watchdog -> abortTurn (errWatchdogAbort);    *)
(* timedOut writes a marker under the retry policy and the lease is not    *)
(* released (wake-path W11). From the abort the resident is not renewable. *)
WatchdogAbort(n, a) ==
    LET r == res[n][a]
        now == Clk(n)
        ok == StoreAccepts(a, r.ep, r.step, {}, now)
    IN
    /\ WatchdogOn
    /\ r.st = "turn"
    /\ IF ok
       THEN Applied(a, r.ep, r.step, n, {}, {}, FALSE, FALSE, now)
       ELSE UNCHANGED <<stepRows, msg, consumeCount, inserts, wdEp, committer, twoNodes, dupStep, badCommit>>
    /\ res' = [res EXCEPT ![n][a] = NoRes]
    /\ UNCHANGED <<rt, off, epoch, holder, exp, tick, clockRead, notices, evicts, budget,
                   retryApplied, oddRefusal>>

(* hibernate (turn.go): a held resident leaves the table, then releases    *)
(* its lease at its epoch (release_lease: stale is a no-op).               *)
Hibernate(n, a) ==
    LET r == res[n][a] IN
    /\ r.st = "held"
    /\ res' = [res EXCEPT ![n][a] = NoRes]
    /\ IF epoch[a] = r.ep
       THEN /\ holder' = [holder EXCEPT ![a] = NoNode]
            /\ exp' = [exp EXCEPT ![a] = -1]
       ELSE UNCHANGED <<holder, exp>>
    /\ UNCHANGED <<rt, off, epoch, stepRows, msg, tick, clockRead, notices, evicts, budget, ghost>>

-----------------------------------------------------------------------------
(* The renewal tick: leases.go leases (the timer at LeaseTTL/3, re-armed   *)
(* from the tick) -> renew. TickStart reads `now`; RenewEnd is the rest of *)
(* the tick: RenewLeases(node, ids, ttl, now) under renewCallDeadline, the *)
(* verdict on what it kept, then lapse(now) (deferred), then compareClock. *)
TickStart(n) ==
    /\ tick[n].ph = "wait"
    /\ Clk(n) >= tick[n].next
    /\ tick' = [tick EXCEPT ![n] = [ph |-> "call", next |-> Clk(n) + Interval, now |-> Clk(n)]]
    /\ UNCHANGED <<rt, off, store, res, clockRead, notices, evicts, budget, ghost>>

(* S: the residents the renewal asks for (renewable: a stalled turn, an    *)
(* aborted one or a waiting re-host is left out). outcome: "ok"; "fail"    *)
(* (an error or past its deadline: applies nothing); "lost" (applied, its  *)
(* reply lost: FailNextAfterApply("RenewLeases")).                         *)
RenewEnd(n, S, outcome) ==
    LET now == tick[n].now
        kept == {a \in S : holder[a] = n}      \* renew_leases: lease_holder = p_node, not closed
        afterRenew ==
            [a \in Actors |->
                LET r == res[n][a] IN
                CASE outcome = "ok" /\ a \in kept -> [r EXCEPT !.proven = now]
                  [] outcome = "ok" /\ a \in S \ kept -> NoRes   \* a zombie: lose
                  [] OTHER -> r]
    IN
    /\ tick[n].ph = "call"
    /\ S \subseteq {a \in Actors : res[n][a].st \in {"turn", "held", "crashing"}}
    /\ outcome \in {"ok", "fail", "lost"}
    /\ exp' = [a \in Actors |->
                  IF outcome # "fail" /\ a \in kept THEN now + TTL ELSE exp[a]]
    /\ res' = [res EXCEPT ![n] =
                  [a \in Actors |->
                      LET r == afterRenew[a] IN
                      IF Live(r) /\ r.proven + TTL < now + Interval + Margin + Skew(n)
                      THEN NoRes ELSE r]]
    \* Guess 2: right after this reading the node's wall clock may step, once
    \* a run, by StepMax either way (NTP, a VM resumed). Lease ends, `proven`
    \* and a claimer's `now` are wall-clock values (LeaseEnd truncates the
    \* monotonic reading away, so the lapse compares walls); the renewal timer
    \* is monotonic, so its real fire time is kept (next moves with the clock);
    \* the stale reading stands until the next compareClock. Stepping here,
    \* right after a reading, is the worst time for a holder (its widening is
    \* stale the longest) and as bad as any for a claimer (any time before its
    \* claim); only +-StepMax, since a smaller step the same way does less.
    /\ \E d \in StepChoices(n) :
          /\ off' = [off EXCEPT ![n] = @ + d]
          /\ stepped' = [stepped EXCEPT ![n] = (@ \/ d # 0)]
          /\ tick' = [tick EXCEPT ![n].ph = "wait", ![n].now = 0, ![n].next = @ + d]
    \* compareClock, last: it may fail (the last reading stands) or read the
    \* offset, off by up to MeasureErr (the midpoint of a call of up to T/12)
    /\ IF ClockMatters
       THEN \/ UNCHANGED <<clockRead, msk>>
            \/ /\ clockRead' = [clockRead EXCEPT ![n] = TRUE]
               /\ \E v \in Readings(n) : msk' = [msk EXCEPT ![n] = v]
       ELSE UNCHANGED <<clockRead, msk>>
    /\ UNCHANGED <<rt, epoch, holder, stepRows, msg, notices, evicts, budget, ghost>>

(* onEvict (leases.go): an evict for a newer epoch loses the resident.     *)
(* The evict watch is best effort (notifyEvict drops on a full channel),  *)
(* so a notice may also be dropped: either way it leaves the watch.        *)
(* Only the newest evict per actor is kept: an older one does nothing a    *)
(* newer one would not (onEvict acts iff the resident's epoch < NewEpoch). *)
Evict(n, a) ==
    LET e == evicts[n][a] IN
    /\ e > 0
    /\ evicts' = [evicts EXCEPT ![n][a] = 0]
    /\ \/ /\ Live(res[n][a]) /\ res[n][a].ep < e
          /\ res' = [res EXCEPT ![n][a] = NoRes]
       \/ UNCHANGED res
    /\ UNCHANGED <<rt, off, store, tick, clockRead, notices, budget, ghost>>

(* A node crash: every resident gone, nothing released, the watches lost; *)
(* it restarts with a fresh renewal timer and no clock reading.            *)
Crash(n) ==
    /\ crashes[n] < MaxCrashes
    /\ crashes' = [crashes EXCEPT ![n] = @ + 1]
    /\ res' = [res EXCEPT ![n] = [a \in Actors |-> NoRes]]
    /\ tick' = [tick EXCEPT ![n] = [ph |-> "wait", next |-> Clk(n) + Interval, now |-> 0]]
    /\ clockRead' = [clockRead EXCEPT ![n] = FALSE]
    /\ UNCHANGED clockv
    /\ notices' = {x \in notices : x[1] # n}
    /\ evicts' = [evicts EXCEPT ![n] = [a \in Actors |-> 0]]
    /\ UNCHANGED <<rt, off, store, lostReplies, failedCommits, dropped, postRetries, ghost>>

(* Time passes. A renewal tick fires within LateMax of its timer and the  *)
(* rest of a tick ends within CallDeadline of its now (the call's deadline *)
(* on the node's timers; the lapse follows it).                           *)
Advance ==
    /\ rt < MaxTime
    /\ \A n \in Nodes :
          /\ tick[n].ph = "call" => Clk(n) + 1 <= tick[n].now + CallDeadline + CancelLate
          /\ tick[n].ph = "wait" => Clk(n) + 1 <= tick[n].next + LateMax
    /\ rt' = rt + 1
    /\ UNCHANGED <<off, store, node, budget, ghost>>

-----------------------------------------------------------------------------
Next ==
    \/ Advance /\ UNCHANGED clockv
    \/ (\E m \in MsgIds, n \in Nodes : Post(m, n)) /\ UNCHANGED clockv
    \/ (\E m \in MsgIds : PostRetry(m)) /\ UNCHANGED clockv
    \/ UNCHANGED clockv /\ \E n \in Nodes, a \in Actors :
          \/ \E via \in {"notice", "reclaim", "poll"} : Claim(n, a, via)
          \/ NoticeTaken(n, a)
          \/ \E ch \in Choices(a, res[n][a].step), o \in {"ok", "lost", "fail"} : Commit(n, a, ch, o)
          \/ Marker(n, a)
          \/ WatchdogAbort(n, a)
          \/ Hibernate(n, a)
          \/ Evict(n, a)
    \/ \E n \in Nodes :
          \/ TickStart(n) /\ UNCHANGED clockv
          \/ \E S \in SUBSET Actors, o \in {"ok", "fail", "lost"} : RenewEnd(n, S, o)
          \/ Crash(n)

Spec == Init /\ [][Next]_vars

-----------------------------------------------------------------------------
(* Invariants *)

\* (1) The epoch fence: every epoch of an actor is committed by one node,
\* and each (epoch, step) at most once.
OneNodePerEpoch == ~twoNodes
OneCommitPerStep == ~dupStep

\* (1b) No commit applied by a node whose lease the store did not show live
\* and held by it at the commit's now (the committer's clock).
CommitsUnderALiveLease == ~badCommit

\* (2) A message is consumed at most once, and a consumed one was consumed
\* by the store's commit (none vanished, none appeared consumed).
NoDoubleConsume == \A m \in MsgIds : consumeCount[m] <= 1
NoneLost == \A m \in MsgIds :
    /\ (msg[m].st = "consumed") <=> (consumeCount[m] = 1)
    /\ (msg[m].st = "none") <=> (inserts[m] = 0)

\* (3) A retried commit is idempotent: a commit at an (epoch, step) whose
\* first attempt applied (reply lost) changes nothing; a post retried under
\* its id adds no row (K-63's class).
RetriedCommitIdempotent == ~retryApplied
PostIdempotent == \A m \in MsgIds : inserts[m] <= 1

\* (4) A withdrawn timer is never consumed, and no turn of a later epoch is
\* handed it.
WithdrawnNeverFires ==
    /\ msg["t"].st = "withdrawn" => consumeCount["t"] = 0
    /\ \A n \in Nodes, a \in Actors :
          ("t" \in res[n][a].batch /\ msg["t"].st = "withdrawn") => res[n][a].ep < wdEp

\* No refusal the protocol does not expect (anything but a stale epoch).
NoOddRefusal == ~oddRefusal

\* (6) The skew margin's promise (wake-path §2, W20; clock.go skewCap): no
\* two nodes are inside a turn of one actor at once.
NoTwoInTurn ==
    \A a \in Actors, n1, n2 \in Nodes :
        (n1 # n2 /\ res[n1][a].st = "turn") => res[n2][a].st # "turn"

\* (5) Epochs only rise (an action property).
EpochsRise == [][\A a \in Actors : epoch'[a] >= epoch[a]]_vars

-----------------------------------------------------------------------------
(* Liveness (second pass): under weak fairness of time, the renewal tick, *)
(* the poll and the commit, a pending due message is eventually consumed  *)
(* or withdrawn. The fault actions get no fairness.                       *)
FairSpec ==
    /\ Spec
    /\ WF_vars(Advance)
    /\ \A n \in Nodes :
          /\ WF_vars(TickStart(n))
          /\ WF_vars(\E S \in SUBSET Actors : RenewEnd(n, S, "ok"))
          /\ \A a \in Actors :
                /\ WF_vars(Claim(n, a, "poll"))
                /\ WF_vars(\E ch \in Choices(a, res[n][a].step) : Commit(n, a, ch, "ok"))
                /\ WF_vars(Marker(n, a))

PendingIsTaken ==
    \A m \in MsgIds : (msg[m].st = "pending") ~> (msg[m].st \in {"consumed", "withdrawn"})

=============================================================================
