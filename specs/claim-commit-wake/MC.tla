---------------------------------- MODULE MC ----------------------------------
EXTENDS ClaimCommitWake, TLC

CONSTANTS OffFirst, OffSecond, OffBias
\* The skew runs' two offsets, in ticks, are OffFirst - OffBias and
\* OffSecond - OffBias (a .cfg file takes no negative number).

\* Nodes are interchangeable (their offsets are state): symmetry for the
\* safety runs with agreeing clocks only (never with liveness).
NodeSym == Permutations(Nodes)

\* every clock agrees with the store's
ZeroOffsets == {[n \in Nodes |-> 0]}

\* one node at OffFirst, the other at OffSecond, against the store's clock
First == CHOOSE x \in Nodes : TRUE
PairOffsets == {[n \in Nodes |-> IF n = First THEN OffFirst - OffBias ELSE OffSecond - OffBias]}

\* Witnesses: each is violated once its fault or path is reached, to show the
\* runs reach what the invariants are about (README, "Reached").
NoLostReply == lostReplies = 0
NoFailedCommit == failedCommits = 0
NoCrash == \A n \in Nodes : crashes[n] = 0
NoWithdrawal == wdEp = 0
NoTimerConsumed == consumeCount["t"] = 0
NoHandover == \A a \in Actors : \A e1, e2 \in 1..MaxEpoch :
                  committer[a][e1] = NoNode \/ committer[a][e2] = NoNode \/ committer[a][e1] = committer[a][e2]
NoStaleRefusal == \A n \in Nodes, a \in Actors : res[n][a].st # "turn" \/ res[n][a].ep = epoch[a]
===============================================================================
