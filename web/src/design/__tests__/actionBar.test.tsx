// The ActionBar (one named group, its verbs inside in order, a danger verb
// still danger) and the Avatar's presence (the ring says active or idle; no
// presence claims none).
import { describe, expect, it } from 'vitest';
import { render, screen, within } from '@testing-library/react';
import { ActionBar, Avatar, Button } from '..';
import { Stop } from '../icons';

describe('ActionBar', () => {
  it('is one named group holding its verbs in order, each still a button of its own', () => {
    render(
      <ActionBar label="Session actions">
        <Button>Archive</Button>
        <Button danger icon={Stop}>Terminate</Button>
      </ActionBar>,
    );
    const bar = screen.getByRole('group', { name: 'Session actions' });
    expect(within(bar).getAllByRole('button').map((b) => b.textContent)).toEqual(['Archive', 'Terminate']);
    expect(within(bar).getByRole('button', { name: 'Terminate' }).className).toMatch(/danger/);
  });

  it('holds a single verb', () => {
    render(<ActionBar label="One"><Button>Terminate</Button></ActionBar>);
    expect(within(screen.getByRole('group', { name: 'One' })).getAllByRole('button')).toHaveLength(1);
  });
});

describe('Avatar presence', () => {
  it('active and idle are on the mark; none claims nothing; the initial stays', () => {
    const { container } = render(<><Avatar subject="Richard" presence="active" /><Avatar subject="Tim" presence="idle" /><Avatar subject="Ana" /></>);
    const marks = Array.from(container.querySelectorAll('[aria-hidden="true"]'));
    expect(marks.map((m) => m.getAttribute('data-presence'))).toEqual(['active', 'idle', null]);
    expect(marks.map((m) => m.textContent)).toEqual(['R', 'T', 'A']);
  });
});
