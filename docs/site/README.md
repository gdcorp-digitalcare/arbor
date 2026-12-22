# The Arbor page

`arbor-architecture.html` is the page that explains what Arbor is: two example apps,
how the runtime works, an honest comparison with other frameworks, and where Arbor is
the wrong choice. The page was first written on 2026-11-05 and is published as a
Claude artifact, shared by link, from this file and the screenshots in `shots/`.

## What is here

| Path | What |
|---|---|
| `arbor-architecture.html` | The page as published. A fragment: the publisher wraps it in `<html>` and `<body>` |
| `shots/` | Screenshots of the operator console, from real runs of the sample apps on release v0.1.0 |
| `build/rebuild.py` | Builds the page: `python3 docs/site/build/rebuild.py docs/site/build/base.html docs/site/arbor-architecture.html` |
| `build/more.py`, `tables.py`, `wording.py` | The later sections, the two comparison tables as data, and the wording pass |
| `build/base.html` | An earlier version of the page. The build takes its oldest figures and styles from here |
| `build/clientdemo/chat.mjs` | The client script shown on the page |
| `build/run/program.js` | The program a model wrote in the live run of seed 18, shown on the page unedited |

The build is layered: `rebuild.py` lifts the early figures out of `base.html` and adds
everything written after it. The routing example on the page is read from
`examples/seed/17-router/app.ts`. The output is byte-for-byte the published page. A change
to a table goes in `tables.py`; a change to a figure or a section goes in the file that
builds it; then run the build.

## Keeping the page true

Every claim about Arbor on the page was checked against the code or a real run on the
day it was written, and the page says which figures are examples. The claims about
other projects come from their public documentation on 2026-11-05 and will go stale:
check a cell before relying on the table. The screenshots are of a scratch node, not a
production one, and show sample apps only.

To take the screenshots again: start a node from a release binary on a spare port with
its own `--data-dir`, `arbor seed` the sample apps, run a conversation through each
with `arbor session`, and capture `/ui/sessions/<id>/<tab>` with a headless browser.
