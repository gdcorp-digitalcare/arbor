/*
 * An atom: the console's day, night or system choice, a Segmented of three
 * icons (Sun, Moon, Device) with the word as each one's name and title.
 *
 * The kit selects night by data-scheme="dark" on a root (theme.css); it has no
 * media query of its own, so System is resolved here from prefers-color-scheme
 * and followed while it changes. The choice is kept in localStorage under
 * arbor.theme (absent, invalid or unreadable is system), and applied to <html>
 * as data-scheme; a root that sets its own data-scheme (the console's)
 * reads useScheme() so it follows too.
 */
import { useSyncExternalStore } from 'react';
import { Segmented } from './Field';
import { Device, Moon, Sun } from './icons';
import s from './ThemeSwitch.module.css';

export type ThemeChoice = 'day' | 'night' | 'system';
export type Scheme = 'light' | 'dark';

export const THEME_KEY = 'arbor.theme';

const OPTIONS = [
  { value: 'day', label: 'Day', icon: Sun },
  { value: 'night', label: 'Night', icon: Moon },
  { value: 'system', label: 'System', icon: Device },
];

function isChoice(v: unknown): v is ThemeChoice {
  return v === 'day' || v === 'night' || v === 'system';
}

/** The stored choice; system when absent, invalid or the storage refuses. */
export function readTheme(): ThemeChoice {
  try {
    const v = window.localStorage.getItem(THEME_KEY);
    return isChoice(v) ? v : 'system';
  } catch {
    return 'system';
  }
}

function systemScheme(): Scheme {
  try {
    return window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light';
  } catch {
    return 'light';
  }
}

/** The scheme a choice draws: day and night as named, system by the media query. */
export function schemeOf(choice: ThemeChoice): Scheme {
  return choice === 'day' ? 'light' : choice === 'night' ? 'dark' : systemScheme();
}

const listeners = new Set<() => void>();
let current: ThemeChoice | undefined;

function choice(): ThemeChoice {
  if (current === undefined) current = readTheme();
  return current;
}

/** Sets data-scheme on <html> from the choice. Call once before the first render to avoid a flash. */
export function applyTheme(c: ThemeChoice = choice()): void {
  document.documentElement.setAttribute('data-scheme', schemeOf(c));
}

/** Records and applies a choice, and tells every reader. */
export function setTheme(c: ThemeChoice): void {
  current = c;
  try { window.localStorage.setItem(THEME_KEY, c); } catch { /* the choice still holds for this page */ }
  applyTheme(c);
  listeners.forEach((l) => l());
}

function subscribe(l: () => void): () => void {
  listeners.add(l);
  let mq: MediaQueryList | undefined;
  const onSystem = () => { if (choice() === 'system') { applyTheme('system'); l(); } };
  try { mq = window.matchMedia('(prefers-color-scheme: dark)'); mq.addEventListener('change', onSystem); } catch { /* no media queries */ }
  return () => { listeners.delete(l); mq?.removeEventListener('change', onSystem); };
}

/** The current choice and its setter. */
export function useTheme(): [ThemeChoice, (c: ThemeChoice) => void] {
  return [useSyncExternalStore(subscribe, choice, () => 'system' as ThemeChoice), setTheme];
}

/** The scheme the current choice draws, for a root that sets its own data-scheme. */
export function useScheme(): Scheme {
  return useSyncExternalStore(subscribe, () => schemeOf(choice()), () => 'light' as Scheme);
}

export function ThemeSwitch() {
  const [value, set] = useTheme();
  return (
    <div className={s.switch}>
      <Segmented size="sm" label="Theme" options={OPTIONS} value={value} onChange={(v) => set(v as ThemeChoice)} />
    </div>
  );
}

/** For tests: forget the cached choice so the next read goes to storage. */
export function resetThemeForTests(): void {
  current = undefined;
}
