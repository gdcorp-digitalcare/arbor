// Seed 18, the run tool: a bookshop's order desk, answered two ways. It
// builds on a one-agent chat (01's shape, an agent instead of an actor), not
// on the whole chain: the point is one new capability.
//
// Three small script tools over the shop's orders (a fixed list in this
// file, so every run reads the same data): orders_page pages through last
// month's orders, ten at a time; order_get reads one order's lines; and
// customer_get reads a customer. Each is declared read-only (`annotations`),
// so the resume rule runs a call of it again after a crash.
//
// Two roots share the tools. `clerk` calls them one by one, as any agent
// does: every page and every customer is a model response and a result in
// its window. `analyst` has the same tools and, new, `.run()`: the run tool,
// whose argument is a short JavaScript program the model writes. The program
// calls the tools (`await tools.orders_page({ page })`), loops over the
// pages, filters, and returns only what the answer needs; every call it
// makes is still a recorded step, so a crash mid-program resumes where it
// stood and nothing is asked twice.
import { agent, bundle, type ToolDef } from '@arbor/sdk';

interface Order { id: string; customer: string; total: number; lines: { title: string; qty: number; price: number }[] }

const titles = ['The Long Road', 'Small Gods', 'A Field Guide to Moss', 'Night Trains', 'Salt and Iron', 'The Quiet Shore', 'Maps of Nowhere'];
const customers: Record<string, { name: string; tier: string }> = {
  c1: { name: 'Ada Brook', tier: 'member' }, c2: { name: 'Ben Ortiz', tier: 'guest' }, c3: { name: 'Chen Wei', tier: 'member' },
  c4: { name: 'Dara Quinn', tier: 'guest' }, c5: { name: 'Eli Novak', tier: 'member' },
};

/** Last month's 34 orders: the same every run (no clock, no chance). */
const orders: Order[] = Array.from({ length: 34 }, (_, i) => {
  const lines = Array.from({ length: 1 + (i % 3) }, (_, j) => ({ title: titles[(i + j) % titles.length]!, qty: 1 + ((i + j) % 4), price: 12 + ((i * 7 + j * 5) % 40) }));
  return { id: `o${String(i + 1).padStart(3, '0')}`, customer: `c${1 + (i % 5)}`, total: lines.reduce((s, l) => s + l.qty * l.price, 0), lines };
});

const pageSize = 10;

const ordersPage: ToolDef = {
  name: 'orders_page',
  description: "Lists last month's orders, ten per page, oldest first: each order's id, customer id and total in dollars. Returns next, the next page's number, or null on the last page.",
  params: { type: 'object', properties: { page: { type: 'integer', description: 'the page, from 1' } }, required: ['page'] },
  output: {
    type: 'object',
    properties: {
      orders: { type: 'array', items: { type: 'object', properties: { id: { type: 'string' }, customer: { type: 'string' }, total: { type: 'number' } }, required: ['id', 'customer', 'total'] } },
      next: { type: ['integer', 'null'] },
    },
    required: ['orders', 'next'],
  },
  annotations: { readOnly: true },
  handler: (args) => {
    const page = Math.max(1, Number(args['page'] ?? 1));
    const slice = orders.slice((page - 1) * pageSize, page * pageSize);
    return { orders: slice.map((o) => ({ id: o.id, customer: o.customer, total: o.total })), next: page * pageSize < orders.length ? page + 1 : null };
  },
};

const orderGet: ToolDef = {
  name: 'order_get',
  description: "Reads one order: its lines (title, quantity, price) and its total.",
  params: { type: 'object', properties: { id: { type: 'string', description: 'the order id, e.g. o007' } }, required: ['id'] },
  annotations: { readOnly: true },
  handler: (args) => {
    const o = orders.find((x) => x.id === String(args['id'] ?? ''));
    if (!o) throw new Error(`no order ${String(args['id'])}`);
    return { id: o.id, customer: o.customer, total: o.total, lines: o.lines };
  },
};

const customerGet: ToolDef = {
  name: 'customer_get',
  description: 'Reads one customer: their name and their tier (member or guest).',
  params: { type: 'object', properties: { id: { type: 'string', description: 'the customer id, e.g. c3' } }, required: ['id'] },
  output: { type: 'object', properties: { id: { type: 'string' }, name: { type: 'string' }, tier: { type: 'string' } }, required: ['id', 'name', 'tier'] },
  annotations: { readOnly: true },
  handler: (args) => {
    const id = String(args['id'] ?? '');
    const c = customers[id];
    if (!c) throw new Error(`no customer ${id}`);
    return { id, ...c };
  },
};

const instructions = "You answer questions about the bookshop's orders from last month. Use the tools; never guess a number. Answer in a sentence or a short list.";

// The clerk calls the tools one by one.
const clerk = agent('clerk', { instructions }).wake('chat').tool(ordersPage).tool(orderGet).tool(customerGet);

// New: the analyst may also answer with a program (the run tool). Its
// description lists the tools a program may call, as TypeScript; the
// program's return value is all that comes back into the window.
const analyst = agent('analyst', {
  instructions: instructions + ' When an answer needs several calls (every page, every order of a customer), write one program with run that makes them and returns only what the answer needs.',
}).wake('chat').tool(ordersPage).tool(orderGet).tool(customerGet)
  .run({ maxCalls: 60, timeout: '30s' });

export default bundle({
  app: 'seed-run',
  roots: [clerk, analyst],
  session: { exposed: [clerk, analyst] },
});
