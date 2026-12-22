// The lane graph on plain data: a lane's run from its branch to its end, a pip
// per row with its name, a click on a pip or a branch selecting its key.
import { describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen } from '@testing-library/react';
import { LaneGraph, laneSpan, type GraphRow } from '../LaneGraph';

const rows: GraphRow[] = [1, 2, 3, 4].map((key, i) => ({ key, top: i * 20, y: i * 20 + 10, bottom: (i + 1) * 20 }));

describe('LaneGraph', () => {
  it('a lane runs from its branch (below the spawn\'s pip) to its end, or to the list\'s foot', () => {
    expect(laneSpan({ id: 'a', name: 'a', colour: 1 }, rows, 80, false)).toEqual({ y0: 0, y1: 80 });
    expect(laneSpan({ id: 'b', name: 'b', colour: 2, from: 2, until: 4 }, rows, 80, true)).toEqual({ y0: 42, y1: 70 });
    // spawned at a key no row shows: from the next row's top
    expect(laneSpan({ id: 'c', name: 'c', colour: 3, from: 0.5 }, rows, 80, false)).toEqual({ y0: 0, y1: 80 });
    expect(laneSpan({ id: 'd', name: 'd', colour: 4, until: 0 }, rows, 80, false)).toBeNull();
  });

  it('a click on a pip or on a branch selects its key', () => {
    const onSelect = vi.fn();
    const { container } = render(
      <LaneGraph
        label="graph" rows={rows} height={80} onSelect={onSelect}
        lanes={[{ id: 'a', name: 'a', colour: 1 }, { id: 'b', name: 'b', colour: 2, from: 2 }]}
        pips={[{ key: 1, lane: 'a', label: 'one' }, { key: 2, lane: 'a', label: 'two' }, { key: 3, lane: 'b', mark: 'tool', label: 'three' }]}
        edges={[{ kind: 'spawn', from: { lane: 'a', key: 2 }, to: { lane: 'b', key: 2 } }]}
      />,
    );
    fireEvent.click(screen.getByRole('button', { name: 'three' }));
    fireEvent.click(container.querySelector('[data-kind="spawn"]')!);
    expect(onSelect.mock.calls).toEqual([[3], [2]]);
    expect(screen.getAllByRole('button').map((b) => b.getAttribute('tabindex'))).toEqual(['-1', '-1', '0']);
  });
});
