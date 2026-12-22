# 18 run

A bookshop's order desk, answered two ways. It builds on a one-agent chat,
not on the whole chain: the point is one new capability, the run tool.

The app has three small script tools over last month's orders (a fixed list
in `app.ts`, so every run reads the same data): `orders_page` pages through
the orders, ten at a time; `order_get` reads one order's lines; and
`customer_get` reads a customer. Each is declared `annotations: { readOnly:
true }`, so a call of it in flight when the node dies runs again on resume.

Two roots share the tools:

- `clerk` calls them one by one, as any agent does.
- `analyst` has the same tools and, new, `.run({ maxCalls: 60, timeout:
  '30s' })`: the run tool. Its argument is a short JavaScript program the
  model writes, the body of an async function, which calls the tools as
  `await tools.orders_page({ page })`, loops, filters, and returns only what
  the answer needs. The tool's description lists the tools a program may
  call as TypeScript (their parameters, and their results where a tool
  declares `output`).

Try it: open a session at each root (`--root clerk`, `--root analyst`) and ask both the same question, "Who
were last month's three biggest spenders, and what did each spend?"

**Without it** (`clerk`): the model does not know how many pages there are, so
it asks for page 1, reads ten orders, asks for page 2, and so on to page 4;
then it calls `customer_get` for the top three. That is five or six model
responses, and all 34 orders sit in its window for the rest of the
conversation.

**With it** (`analyst`): one response, a `run` call whose program is
something like

```js
const spent = {};
for (let page = 1; page; ) {
  const { orders, next } = await tools.orders_page({ page });
  for (const o of orders) spent[o.customer] = (spent[o.customer] ?? 0) + o.total;
  page = next;
}
const top = Object.entries(spent).sort((a, b) => b[1] - a[1]).slice(0, 3);
const who = await Promise.all(top.map(([id]) => tools.customer_get({ id })));
return top.map(([, total], i) => ({ name: who[i].name, total }));
```

and one result, `{"result":[{"name":"Chen Wei","total":1360},{"name":"Ada
Brook","total":1120},{"name":"Ben Ortiz","total":1072}]}`. The program made
seven tool calls; none of them is in the model's window.

Where to look:

- **Activity tab** (the analyst's session): the `run` call, then one row per
  call the program made, `program orders_page {"page":1} → ok` through
  `program customer_get {"id":"c2"} → ok`, then the run call's result. Each
  row is a step of its own: kill the node mid-program and the resumed turn
  runs the program again from the top, every call already made handing back
  its record without running.
- **Exchange drawer** (a step's model call): the analyst's second request
  holds the `run` call and its result and nothing of the 34 orders; the
  clerk's holds every page.
- **Costs**: each call a program makes counts as a tool call, as the clerk's
  do.
- Ask the analyst about an order that does not exist ("what is in orders
  o007 and o099?"): `order_get` fails for o099, which throws into the
  program; a program that does not catch it comes back as the `run` call's
  error, with the message and the line it threw at, and the model reads it
  and tries again.
