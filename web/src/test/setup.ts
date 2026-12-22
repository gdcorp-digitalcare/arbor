// `test.globals` is off, so testing-library's own auto-cleanup never finds a
// global `afterEach` to hook — wire it explicitly, or a render from one test
// leaks DOM into the next.
import { afterEach } from 'vitest';
import { cleanup, configure } from '@testing-library/react';

afterEach(cleanup);

// CI's runners are shared and slow (the suite runs three to four times
// longer there than on a laptop), so a `findBy` or `waitFor` on the first
// render can miss testing-library's one-second default and fail a test that
// measures nothing but time. Five seconds is a bound, not a wait: a passing
// test still returns the moment its condition holds.
configure({ asyncUtilTimeout: 5000 });

// jsdom lacks matchMedia and ResizeObserver, which the kit's components
// reach for during render; stub them so component tests don't need to care.
if (!window.matchMedia) {
  window.matchMedia = (query: string) => ({
    matches: false,
    media: query,
    onchange: null,
    addListener: () => {},
    removeListener: () => {},
    addEventListener: () => {},
    removeEventListener: () => {},
    dispatchEvent: () => false,
  }) as unknown as MediaQueryList;
}

if (!window.ResizeObserver) {
  window.ResizeObserver = class {
    observe() {}
    unobserve() {}
    disconnect() {}
  } as unknown as typeof ResizeObserver;
}

// Node 25+ defines its own global `localStorage`, which is undefined unless
// the process was started with --localstorage-file, and it shadows jsdom's.
// Give the tests a working in-memory Storage whenever the global one is not
// usable, so they run the same on every Node version.
function memoryStorage(): Storage {
  const data = new Map<string, string>();
  return {
    get length() {
      return data.size;
    },
    clear: () => data.clear(),
    getItem: (k: string) => (data.has(k) ? data.get(k)! : null),
    key: (i: number) => Array.from(data.keys())[i] ?? null,
    removeItem: (k: string) => void data.delete(k),
    setItem: (k: string, v: string) => void data.set(k, String(v)),
  };
}
for (const name of ['localStorage', 'sessionStorage'] as const) {
  let usable = false;
  try {
    usable = typeof globalThis[name]?.getItem === 'function';
  } catch {
    usable = false;
  }
  if (!usable) {
    const storage = memoryStorage();
    Object.defineProperty(globalThis, name, { value: storage, configurable: true, writable: true });
    Object.defineProperty(window, name, { value: storage, configurable: true, writable: true });
  }
}

// The viewer's answered calls are memory shared by every page (data/answered.ts): each test starts with none.
import { forgetAnswered } from '../design/data/answered';
afterEach(forgetAnswered);
