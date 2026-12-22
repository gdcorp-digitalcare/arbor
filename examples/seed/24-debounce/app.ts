// Seed 24, debounce: an actor that waits for a pause. Each message the
// customer types withdraws the wake the last one set and sets a fresh one,
// ten seconds out (ctx.send to itself returns a handle; ctx.withdraw takes
// it back while it is pending). When ten seconds pass with nothing new, the
// wake arrives and the actor answers once, for everything typed since.
// A ticker beside it shows the other common shape: a recurring timer that
// re-arms on each tick and stops when told to, by withdrawing the next one.
import { actor, bundle, isMessage } from '@arbor/sdk';

type Desk = { pending: string[]; wake: string };

const desk = actor('desk', { state: { pending: [], wake: '' } as Desk })
  .wake('chat')
  .receive((ctx, batch) => {
    for (const m of batch) {
      if (isMessage(m, 'user_msg')) {
        ctx.state.pending.push(m.body.text);
        // the last wake is stale: take it back with this step, set a fresh one
        if (ctx.state.wake) ctx.withdraw(ctx.state.wake);
        ctx.state.wake = ctx.send(ctx.self, 'settled', {}, { in: '10s' });
      } else if (m.type === 'settled' && m.id === ctx.state.wake) {
        const n = ctx.state.pending.length;
        ctx.emit('reply', { text: `Got ${n} message${n === 1 ? '' : 's'}: ${ctx.state.pending.join(' / ')}` });
        ctx.state.pending = [];
        ctx.state.wake = '';
      }
    }
  });

type Ticker = { next: string; ticks: number };

const ticker = actor('ticker', { state: { next: '', ticks: 0 } as Ticker })
  .wake('chat')
  .receive((ctx, batch) => {
    for (const m of batch) {
      const text = isMessage(m, 'user_msg') ? m.body.text.trim().toLowerCase() : '';
      if (text === 'start' && !ctx.state.next) {
        ctx.state.next = ctx.send(ctx.self, 'tick', {}, { in: '1m' });
        ctx.emit('reply', { text: 'ticking every minute' });
      } else if (text === 'stop') {
        // the pending tick is taken back: no tick comes again
        const withdrawn = ctx.state.next !== '' && ctx.withdraw(ctx.state.next).withdrawn;
        ctx.state.next = '';
        ctx.emit('reply', { text: withdrawn ? `stopped after ${ctx.state.ticks} ticks` : 'not ticking' });
      } else if (m.type === 'tick' && m.id === ctx.state.next) {
        ctx.state.ticks += 1;
        ctx.state.next = ctx.send(ctx.self, 'tick', {}, { in: '1m' });
        ctx.emit('reply', { text: `tick ${ctx.state.ticks}` });
      }
    }
  });

export default bundle({ app: 'seed-debounce', roots: [desk, ticker], session: { exposed: [desk, ticker] } });
