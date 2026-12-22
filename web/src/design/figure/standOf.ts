// The Stand's inputs from the Overview's view: as many trees as the session
// has steps (24 to 72, so a young session still reads as a stand and a long
// one does not crowd the patch), placed by a hash of its id, so each session
// grows its own stand and grows it the same way every time. An app's stand is
// its steps today, placed by its name (an app is named, not numbered).
import type { SessionOverviewView } from '../data/views';
import type { AppOverviewView } from '../data/appViews';
import type { StandInput } from './standFigure';

const FEWEST = 24;
const MOST = 72;

/** A 32-bit FNV-1a hash of a string. */
export function hash32(s: string): number {
  let h = 0x811c9dc5;
  for (let i = 0; i < s.length; i++) {
    h ^= s.charCodeAt(i);
    h = Math.imul(h, 0x01000193);
  }
  return h >>> 0;
}

const clamp = (n: number) => Math.min(MOST, Math.max(FEWEST, n));

/** Any session view that carries its id and its step count (the overview's, the topology's). */
type StandSource = { head: Pick<SessionOverviewView['head'], 'id'>; steps: Pick<SessionOverviewView['steps'], 'count'> };

export function standOf(view: StandSource): StandInput {
  return { count: clamp(view.steps.count), seed: hash32(view.head.id) };
}

/** An app's stand: its steps today, held between 24 and 72, placed by its name. */
export function appStandOf(view: AppOverviewView): StandInput {
  return { count: clamp(view.steps.today), seed: hash32(view.head.name) };
}
