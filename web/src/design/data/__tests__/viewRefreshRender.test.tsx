// The bar's indicator listens to the query cache; a view that mounts builds
// its query during its own render, which the cache announces at once. The
// indicator must not set its state then (React: "Cannot update a component
// while rendering a different component").
import { afterEach, describe, expect, it, vi } from 'vitest';
import { act, render, screen } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Router } from 'wouter';
import { memoryLocation } from 'wouter/memory-location';
import { useView } from '../useView';
import { ViewRefresh } from '../ViewRefresh';

function Probe({ name }: { name: string }) {
  const q = useView([name], { mock: async () => 1, api: async () => 1 });
  return <p>{q.data === undefined ? `reading ${name}` : `read ${name}`}</p>;
}

describe('the indicator over views that mount later', () => {
  afterEach(() => { vi.restoreAllMocks(); });

  it('a view mounting while the indicator is shown raises no render-phase update', async () => {
    const err = vi.spyOn(console, 'error').mockImplementation(() => {});
    const { hook, searchHook } = memoryLocation({ path: '/?source=api' });
    const qc = new QueryClient();
    const tree = (names: string[]) => (
      <QueryClientProvider client={qc}><Router hook={hook} searchHook={searchHook}>
        <ViewRefresh />{names.map((n) => <Probe key={n} name={n} />)}
      </Router></QueryClientProvider>
    );
    const { rerender } = render(tree(['a']));
    expect(await screen.findByText('read a')).toBeTruthy();
    await act(async () => { rerender(tree(['a', 'b'])); });
    expect(await screen.findByText('read b')).toBeTruthy();
    const said = err.mock.calls.map((c) => String(c[0]) + c.slice(1).join(' ')).filter((m) => /while rendering a different component/.test(m));
    expect(said).toEqual([]);
  });
});
