// EntityRef: every kind resolves to its page from console/paths.ts; peek opens the drawer instead.
import { describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen } from '@testing-library/react';
import { EntityRef, type EntityRefProps } from '../EntityRef';
import { href } from '../../console/paths';

const CASES: [EntityRefProps, string][] = [
  [{ kind: 'app', app: 'support' }, '/apps/support'],
  [{ kind: 'revision', app: 'support', id: 'r2' }, '/apps/support/revisions/r2'],
  [{ kind: 'release', app: 'support', id: '0.1.0-dev.1' }, '/apps/support/revisions/releases/0.1.0-dev.1'],
  [{ kind: 'ingress', app: 'support', id: 'latest' }, '/apps/support/deployments?ingress=latest'],
  [{ kind: 'placement', id: 'eu-1' }, '/nodes?placement=eu-1'],
  [{ kind: 'node', id: 'node-a' }, '/nodes?node=node-a'],
  // a session and its actors are an app's: their addresses are under it
  [{ kind: 'actor', app: 'support', session: 's1', id: 'front' }, '/apps/support/sessions/s1/topology/actors/front'],
  [{ kind: 'session', app: 'support', session: 's1' }, '/apps/support/sessions/s1'],
  [{ kind: 'partition', app: 'support', id: 'acme' }, '/apps/support/sessions?partition=acme'],
];

describe('EntityRef', () => {
  it.each(CASES)('%o links to its page', (props, path) => {
    render(<EntityRef {...props}>the ref</EntityRef>);
    expect(screen.getByRole('link', { name: 'the ref' }).getAttribute('href')).toBe(href(path));
  });

  it('shows the id when given no children, medium when asked', () => {
    render(<EntityRef kind="revision" app="support" id="r2" weight="medium" />);
    expect(screen.getByRole('link', { name: 'r2' }).getAttribute('data-weight')).toBe('medium');
  });

  it('a session given no children shows its id, not its app', () => {
    render(<EntityRef kind="session" app="support" session="s1" />);
    expect(screen.getByRole('link', { name: 's1' }).getAttribute('href')).toBe(href('/apps/support/sessions/s1'));
  });

  it('peek: still the page\'s address, but a plain click opens the drawer and does not navigate', () => {
    const peek = vi.fn();
    render(<EntityRef kind="actor" app="support" session="s1" id="front" peek={peek} />);
    const link = screen.getByRole('link', { name: 'front' });
    expect(link.getAttribute('href')).toBe(href('/apps/support/sessions/s1/topology/actors/front'));
    expect(fireEvent.click(link)).toBe(false);
    expect(peek).toHaveBeenCalledOnce();
    fireEvent.click(link, { metaKey: true });
    expect(peek).toHaveBeenCalledOnce();
  });
});
