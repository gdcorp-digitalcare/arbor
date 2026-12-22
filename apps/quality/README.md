# The quality app

Arbor's own app of the agents the quality module drives (`docs/2026-11-08-design-eval-v2.md` §4,
`docs/2026-10-04-design-resource.md` §7): the grader an eval names as its judge, and the simulated
user a case may put in the participant's seat. Every node publishes it at boot as
`arbor-quality` unless `--no-quality-app`.

| Root | Reads | Answers |
|---|---|---|
| `grader` | an eval's rubric, the score names to answer, the session's ledger up to a moment's end with the part to judge marked | `score({scores: {<name>: 0..1, …}, reason})` |
| `user` | its persona, its goal, the scenario, the conversation so far; then each of the agent's replies | a message per turn, as the person; `done({outcome: "met" \| "given_up", reason})` once |

**The grader.** An eval whose judge names no agent (`judge: {rubric, score?}`) is graded by
`grader`: for each moment its matcher finds and its checks pass, the quality module opens a
session of this app labelled `quality.eval`, `quality.graded` (the session graded) and
`quality.role: judge`, feeds it one message and reads its `score` call from the ledger, so
the answer is structured by the tool's schema and never parsed out of prose. The score the
eval names (default `score`) is the grade; the others are the grade's measures. A replay a
run grades is judged the same way, the judge's session let go once the grade is taken.

**The simulated user.** A case whose feed is `simulated` opens a replay of this app per
cell, labelled `quality.role: user` beside the run's marks, and tells the `user` root who
it is, what it wants and where the conversation stands. Each of its replies is posted to
the cell's replay as the participant's message, and what the agent under test says back is
posted to the user, until the user calls `done` (the goal met or given up), the case's turn
limit, or the case's until.

The agents run on the model the environment's settings map the `quality` role to (unmapped,
the node's `--model`). A session's budget is $0.50. A replay's cost is counted in the run's
summary, never in the spend record.

An app may declare its own judge: a root agent of its own with a `score` tool of the
grader's shape, named by an eval (`judge: {agent: <root>}`).
