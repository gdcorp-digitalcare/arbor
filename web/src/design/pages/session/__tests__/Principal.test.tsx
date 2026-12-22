// Who an actor acts for and whom a step acted for, as the session pages mark
// them, on the mock (front is bound to Ana: mock/topology.ts; its calls act
// for her and its order lookups go through her orders connection:
// mock/ledger.ts): the Topology's row and the actor's head carry the person's
// name with its mark (never a subject); an actor of the app's has none; the
// Ledger's row of a step that acted for someone has the mark; the step's
// drawer says "acted for ‹name› through ‹connection›".
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { render, screen, within } from '@testing-library/react';

vi.mock('../../../editor/MonacoJson', () => ({ default: () => { throw new Error('no Monaco in jsdom'); } }));
import { Router } from 'wouter';
import { memoryLocation } from 'wouter/memory-location';
import { TopologyBody } from '../Topology';
import { ActorBody } from '../Actor';
import { LedgerBody } from '../Ledger';
import { CommitBody } from '../LedgerStep';
import { resetLiveMocks, sessionOverviewView } from '../../../data/mock/session';
import { sessionActor, topologyViewOf } from '../../../data/mock/topology';
import { ledgerViewOf, resetLedgerMocks, stepDetailOf } from '../../../data/mock/ledger';
import { SESSION } from '../../../story/pages/session-fixture';

function renderAt(node: React.ReactNode, path: string) {
  const { hook, searchHook } = memoryLocation({ path });
  return render(<Router hook={hook} searchHook={searchHook}>{node}</Router>);
}

describe('principals and acted-for on the session pages (mock)', () => {
  beforeEach(() => {
    resetLiveMocks();
    resetLedgerMocks();
  });

  it('the Topology: front\'s row says it acts for Ana; an actor of the app\'s has no mark', () => {
    const view = topologyViewOf(sessionOverviewView());
    renderAt(<TopologyBody view={view} />, `/apps/${SESSION.app}/sessions/${SESSION.id}/topology`);
    const front = document.querySelector<HTMLElement>('li[data-actor="front"]')!;
    const mark = within(front).getByRole('img', { name: 'acts for Ana' });
    expect(mark.textContent).toBe('Ana');
    expect(within(document.querySelector<HTMLElement>('li[data-actor="triage"]')!).queryByRole('img', { name: /^acts for/ })).toBeNull();
  });

  it('the actor\'s head: the same mark beside its kind', async () => {
    const view = await sessionActor(SESSION.id, 'front');
    renderAt(<ActorBody view={view} />, `/apps/${SESSION.app}/sessions/${SESSION.id}/actors/front`);
    const title = screen.getByRole('region', { name: 'The actor' });
    expect(within(title).getByRole('img', { name: 'acts for Ana' })).toBeTruthy();
  });

  it('the Ledger: a step that acted for Ana is marked; one of the app\'s is not', () => {
    const view = ledgerViewOf(sessionOverviewView());
    // the whole ledger: every step a row (the Ledger is the literal record)
    renderAt(<LedgerBody view={view} />, `/apps/${SESSION.app}/sessions/${SESSION.id}/ledger`);
    const step22 = document.querySelector<HTMLElement>('tr[data-step="22"]')!;
    expect(within(step22).getByRole('img', { name: 'acted for Ana' })).toBeTruthy();
    const step18 = document.querySelector<HTMLElement>('tr[data-step="18"]')!;
    expect(within(step18).queryByRole('img', { name: /^acted for/ })).toBeNull();
  });

  it('the step\'s drawer: "acted for Ana through orders"', () => {
    const view = ledgerViewOf(sessionOverviewView());
    const d = stepDetailOf(view, 22)!;
    renderAt(<CommitBody app={view.head.app} session={view.head.id} d={d} onOpenStep={() => {}} />, '/');
    const list = screen.getByRole('list', { name: 'Acted for' });
    expect(within(list).getAllByRole('listitem').map((li) => li.textContent)).toEqual(['acted for Ana through orders']);
  });
});
