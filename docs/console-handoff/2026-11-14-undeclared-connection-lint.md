# 2026-11-14: a new lint rule `connections/undeclared` (error) refuses an undeclared connection named by literal (`script/build/lint_modules.go`)

Nothing was renamed or removed. A build now has one more error rule, shown like every lint rule.

**What it catches.** `ctx.needConnection('<name>')` or `ctx.connections.status('<name>')` with a string literal the
bundle's `uses.connections` does not declare. Before, the call was refused only at run time (`not_found.connection`). A
name built at run time still passes the build and is refused at the call.

**Where the console meets it.** `POST /v1/admin/build` (the editor's Save, `arbor deploy`) and the console module's
`write_sources` / `check_build` answers carry a diagnostic of code `connections/undeclared`, severity `error`, with a
position; `ok` is `false` and nothing is published. A deploy through the route that refuses the build answers
`req.invalid.params` ("lint failed"), detail field `lint`, code `connections/undeclared`. The message names the
connection and the declared ones. The rule is in the lint rule listing like the others.

The SDK's `ModelDefaults` unions also grew (`api` gained `anthropic`, `reasoning` gained `xhigh` and `max`): the editor's
types (`GET /v1/admin/sdk/types`) show them; a form that lists them from a hard-coded set should follow the node's lists.
