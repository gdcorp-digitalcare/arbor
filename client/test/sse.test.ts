import { describe, expect, it } from 'vitest';
import { readSSE } from '../src/index.js';

const body = (...chunks: string[]) => new ReadableStream<Uint8Array>({
  start(c) { for (const k of chunks) c.enqueue(new TextEncoder().encode(k)); c.close(); },
});

describe('readSSE', () => {
  it('reads events across chunks, CRLF and CR, comments, multi-line data and ids', async () => {
    let comments = 0;
    const got = [];
    for await (const e of readSSE(body(': ka\r\n\r\nevent: a\r\nid: 7\r\ndata: x\r\ndata: y\r', '\n\r\ndata: z\r\r\n'), () => { comments += 1; })) got.push(e);
    expect(got).toEqual([{ event: 'a', id: '7', data: 'x\ny' }, { event: 'message', data: 'z' }]);
    expect(comments).toBe(1);
  });

  it('cancels the body when the consumer stops early', async () => {
    let cancelled = false;
    const s = new ReadableStream<Uint8Array>({
      pull(c) { c.enqueue(new TextEncoder().encode('data: 1\n\n')); },
      cancel() { cancelled = true; },
    });
    for await (const e of readSSE(s)) { expect(e.data).toBe('1'); break; }
    expect(cancelled).toBe(true);
  });
});
