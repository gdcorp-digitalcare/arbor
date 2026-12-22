# 06 team

Adds children to the notes app. `.subagents({ template: researcher })` lets
the front agent start `researcher` agents: the model is given `spawn`, `join`,
`send` and `close`. The front agent spawns one researcher per question, gives
each a short name, calls `join` to wait for all their reports, answers with a
combined summary and closes them. Each researcher calls `set_status` to say
what it is checking.

Ask several independent questions in one message, for example "When was War
and Peace published, who translated the first English Don Quixote, and how
long is Middlemarch?". The front agent answers once every researcher has
reported.

The Forest tab is the tree of agents in this session: the front agent and
under it each researcher by name, with the one-line summary of its task, its
current task status ("checking publication dates", then "reported") and its
lifecycle (running, closed). Click a researcher to inspect it. The Topology
tab draws the same forest as a graph against the bundle's templates. The
Ledger has one block per agent activation, so you can follow each researcher
from its boot to its report; open its step in the Exchange drawer to see the
task it was given.
