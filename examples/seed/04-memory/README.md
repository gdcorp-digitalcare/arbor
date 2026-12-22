# 04 memory

Adds working memory to the labels app. `bundle({ uses: { memory: {} } })`
declares the node's memory module, which gives every agent of the app a
`remember` tool for facts worth keeping (and `recall` and `forget`);
`.context({ maxInputTokens: 4000 })` keeps every request under about 4000
input tokens: past that, the older part of the conversation is folded into a
summary. Anything that folded away is still one `recall` call away.

Tell the agent something specific first: "My name is Ada and I only read
Russian novels." Then paste a long filler (a few pages of any text) and ask it
to summarize, so the window overflows and folds. Now ask "What did I say I
like to read?": the detail is no longer in the window, so the agent calls
`recall` (or reads the fact it remembered) and answers.

The Memory tab shows the agent's working memory: `fact` entries are what it
remembered, `span` entries are the stretches of conversation that folded
away; the memory events underneath record each fold and recall. Open the step
after the fold in the Exchange drawer to see the summary standing in for the
older messages, and the step with the `recall` call to see what came back.
