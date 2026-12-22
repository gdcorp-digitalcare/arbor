// The shell's remembered state: the clamp, the parse, and the hook's storage
// (remembered under arbor.shell.<key>, and the same without storage).
import { afterEach, describe, expect, it, vi } from 'vitest';
import { act, renderHook } from '@testing-library/react';
import { RAIL_MAX, RAIL_MIN, RAIL_WIDTH, clampWidth, parseShellState, shellKey, useShellState } from '../state';

afterEach(() => {
  vi.unstubAllGlobals();
  localStorage.clear();
});

describe('clampWidth', () => {
  it('holds a width to its bounds and rounds it', () => {
    expect(clampWidth(300)).toBe(300);
    expect(clampWidth(100)).toBe(RAIL_MIN);
    expect(clampWidth(900)).toBe(RAIL_MAX);
    expect(clampWidth(250.6)).toBe(251);
    expect(clampWidth(150, 100, 200)).toBe(150);
  });

  it('a width that is not a number is the default, held the same way', () => {
    expect(clampWidth(Number.NaN)).toBe(RAIL_WIDTH);
    expect(clampWidth(Number.POSITIVE_INFINITY)).toBe(RAIL_WIDTH);
    expect(clampWidth(Number.NaN, 100, 200)).toBe(200);
  });

  it('bounds that cross give the minimum', () => {
    expect(clampWidth(300, 400, 200)).toBe(400);
  });
});

describe('parseShellState', () => {
  const fallback = { width: RAIL_WIDTH, collapsed: false };

  it('reads a stored state, clamping its width', () => {
    expect(parseShellState('{"width":260,"collapsed":true}', fallback)).toEqual({ width: 260, collapsed: true });
    expect(parseShellState('{"width":9000,"collapsed":false}', fallback)).toEqual({ width: RAIL_MAX, collapsed: false });
    expect(parseShellState('{"width":10}', fallback, 150, 300)).toEqual({ width: 150, collapsed: false });
  });

  it('falls back where the value is absent, unreadable or of the wrong type', () => {
    expect(parseShellState(null, fallback)).toBe(fallback);
    expect(parseShellState('', fallback)).toBe(fallback);
    expect(parseShellState('{not json', fallback)).toBe(fallback);
    expect(parseShellState('null', fallback)).toBe(fallback);
    expect(parseShellState('42', fallback)).toBe(fallback);
    expect(parseShellState('{"width":"wide","collapsed":"yes"}', fallback)).toEqual(fallback);
  });
});

describe('useShellState', () => {
  it('starts from the initial state and remembers a change under arbor.shell.<key>', () => {
    const { result } = renderHook(() => useShellState('t1', { initial: { collapsed: true } }));
    expect(result.current.width).toBe(RAIL_WIDTH);
    expect(result.current.collapsed).toBe(true);
    act(() => result.current.onToggle());
    act(() => result.current.onResize(999));
    expect(result.current.collapsed).toBe(false);
    expect(result.current.width).toBe(RAIL_MAX);
    expect(shellKey('t1')).toBe('arbor.shell.t1');
    expect(JSON.parse(localStorage.getItem('arbor.shell.t1')!)).toEqual({ width: RAIL_MAX, collapsed: false });
  });

  it('reads what was remembered', () => {
    localStorage.setItem('arbor.shell.t2', JSON.stringify({ width: 280, collapsed: true }));
    const { result } = renderHook(() => useShellState('t2'));
    expect(result.current).toMatchObject({ width: 280, collapsed: true });
  });

  it('a new key reads its own state', () => {
    localStorage.setItem('arbor.shell.b', JSON.stringify({ width: 240, collapsed: true }));
    const { result, rerender } = renderHook(({ k }) => useShellState(k), { initialProps: { k: 'a' } });
    expect(result.current.width).toBe(RAIL_WIDTH);
    rerender({ k: 'b' });
    expect(result.current).toMatchObject({ width: 240, collapsed: true });
  });

  it('works the same when storage throws on every read and write', () => {
    const denied = () => { throw new Error('denied'); };
    vi.stubGlobal('localStorage', { getItem: denied, setItem: denied, removeItem: denied, clear: () => {}, key: denied, length: 0 });
    const { result } = renderHook(() => useShellState('t3'));
    expect(result.current.collapsed).toBe(false);
    act(() => result.current.setCollapsed(true));
    act(() => result.current.onResize(220));
    expect(result.current).toMatchObject({ width: 220, collapsed: true });
  });
});
