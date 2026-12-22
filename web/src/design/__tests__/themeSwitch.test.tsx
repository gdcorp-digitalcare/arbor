// The ThemeSwitch: three options, the chosen one follows the stored value,
// a click writes the scheme on <html> and the storage.
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { ThemeSwitch, THEME_KEY, resetThemeForTests } from '../ThemeSwitch';

beforeEach(() => {
  window.localStorage.clear();
  document.documentElement.removeAttribute('data-scheme');
  resetThemeForTests();
});
afterEach(cleanup);

const chosen = () => screen.getAllByRole('radio').filter((r) => r.getAttribute('aria-checked') === 'true').map((r) => r.getAttribute('aria-label'));

describe('ThemeSwitch', () => {
  it('offers Day, Night and System, each named and titled', () => {
    render(<ThemeSwitch />);
    const radios = screen.getAllByRole('radio');
    expect(radios.map((r) => r.getAttribute('aria-label'))).toEqual(['Day', 'Night', 'System']);
    expect(radios.map((r) => r.getAttribute('title'))).toEqual(['Day', 'Night', 'System']);
  });

  it('chooses System when nothing, or nonsense, is stored', () => {
    window.localStorage.setItem(THEME_KEY, 'purple');
    render(<ThemeSwitch />);
    expect(chosen()).toEqual(['System']);
  });

  it('follows the stored value', () => {
    window.localStorage.setItem(THEME_KEY, 'night');
    render(<ThemeSwitch />);
    expect(chosen()).toEqual(['Night']);
  });

  it('writes the scheme and the storage on a click', () => {
    render(<ThemeSwitch />);
    fireEvent.click(screen.getByRole('radio', { name: 'Night' }));
    expect(document.documentElement.getAttribute('data-scheme')).toBe('dark');
    expect(window.localStorage.getItem(THEME_KEY)).toBe('night');
    expect(chosen()).toEqual(['Night']);
    fireEvent.click(screen.getByRole('radio', { name: 'Day' }));
    expect(document.documentElement.getAttribute('data-scheme')).toBe('light');
    expect(window.localStorage.getItem(THEME_KEY)).toBe('day');
  });
});
