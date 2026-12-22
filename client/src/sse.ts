// Server-sent events read through fetch: EventSource cannot carry an
// Authorization header. The parser follows the protocol's line rules
// (LF, CR or CRLF; comments; one data line per line of the payload).

export interface SSEEvent {
  event: string;
  data: string;
  id?: string;
}

const EOL = /\r\n|\r|\n/;

/**
 * The events of a text/event-stream body, until it ends; a broken stream
 * throws. A comment line (the node's keep-alive) yields nothing but is told
 * to onComment, when given.
 */
export async function* readSSE(body: ReadableStream<Uint8Array>, onComment?: () => void): AsyncGenerator<SSEEvent> {
  const reader = body.getReader();
  const dec = new TextDecoder();
  let buf = '';
  let event = '';
  let id: string | undefined;
  let data: string[] = [];
  let ended = false;
  try {
    for (;;) {
      const { value, done } = await reader.read();
      if (done) {
        ended = true;
        return;
      }
      buf += dec.decode(value, { stream: true });
      for (;;) {
        const m = EOL.exec(buf);
        // a CR at the end of what came may be the first half of a CRLF
        if (!m || (m[0] === '\r' && m.index === buf.length - 1)) break;
        const line = buf.slice(0, m.index);
        buf = buf.slice(m.index + m[0].length);
        if (line === '') {
          if (data.length) yield { event: event || 'message', data: data.join('\n'), ...(id !== undefined ? { id } : {}) };
          event = '';
          id = undefined;
          data = [];
          continue;
        }
        if (line.startsWith(':')) {
          onComment?.();
          continue;
        }
        const i = line.indexOf(':');
        const field = i < 0 ? line : line.slice(0, i);
        let v = i < 0 ? '' : line.slice(i + 1);
        if (v.startsWith(' ')) v = v.slice(1);
        if (field === 'event') event = v;
        else if (field === 'data') data.push(v);
        else if (field === 'id') id = v;
      }
    }
  } finally {
    if (!ended) await reader.cancel().catch(() => undefined);
    reader.releaseLock();
  }
}
