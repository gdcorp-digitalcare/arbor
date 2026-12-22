// The Stand's inputs from the Overview's view: the count is the step count
// held between 24 and 72, and the seed is the same for the same id.
import { describe, expect, it } from 'vitest';
import { sessionOverviewView } from '../../data/mock/session';
import { appOverviewView } from '../../data/mock/app';
import { appStandOf, standOf } from '../standOf';

const withSteps = (count: number, id = 'a') => {
  const v = sessionOverviewView(id);
  return { ...v, steps: { ...v.steps, count } };
};

describe('standOf', () => {
  it('the count is the step count, held between 24 and 72', () => {
    expect(standOf(withSteps(0)).count).toBe(24);
    expect(standOf(withSteps(36)).count).toBe(36);
    expect(standOf(withSteps(500)).count).toBe(72);
  });

  it('the seed is stable for an id, a 32-bit integer, and differs between ids', () => {
    const a = standOf(sessionOverviewView('0ee431f0-8d2a-4c1e-9b7f-3a6c5d2e1f00')).seed;
    expect(standOf(sessionOverviewView('0ee431f0-8d2a-4c1e-9b7f-3a6c5d2e1f00')).seed).toBe(a);
    expect(Number.isInteger(a) && a >= 0 && a < 2 ** 32).toBe(true);
    expect(standOf(sessionOverviewView('91c0aa17-5d6e-4f70-8a9b-c0d1e2f3a455')).seed).not.toBe(a);
  });
});

describe('appStandOf', () => {
  const withToday = (today: number, name = 'support') => {
    const v = appOverviewView(name);
    return { ...v, steps: { ...v.steps, today } };
  };
  it('the count is the steps today, held between 24 and 72', () => {
    expect(appStandOf(withToday(3)).count).toBe(24);
    expect(appStandOf(withToday(50)).count).toBe(50);
    expect(appStandOf(withToday(2875)).count).toBe(72);
  });
  it('the seed is the name\'s, the same for the same name and not for another', () => {
    expect(appStandOf(withToday(50)).seed).toBe(appStandOf(withToday(60)).seed);
    expect(appStandOf(withToday(50, 'cairn')).seed).not.toBe(appStandOf(withToday(50)).seed);
  });
});
