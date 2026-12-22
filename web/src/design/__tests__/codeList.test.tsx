// A list of values is a code list, never a row of badges: each value an item
// in the code face, no Tag's box, the list named.
import { describe, expect, it } from 'vitest';
import { render, screen, within } from '@testing-library/react';
import { CodeList } from '../CodeList';

describe('CodeList', () => {
  it('each value an item in the code face, the list named, no boxed tags', () => {
    const scopes = ['read:jira-work', 'https://www.googleapis.com/auth/calendar.readonly', 'offline_access'];
    const { container } = render(<CodeList items={scopes} label="Scopes" />);
    const list = screen.getByRole('list', { name: 'Scopes' });
    const items = within(list).getAllByRole('listitem');
    expect(items.map((li) => li.textContent)).toEqual(scopes);
    for (const li of items) expect(li.firstElementChild!.className).toMatch(/mono/);
    expect(container.querySelector('[class*="tag"]')).toBeNull();
  });

  it('its size and tone are the caller\'s, from the quiet end of the scale', () => {
    render(<CodeList items={['http', 'a2a']} label="Kinds" size="xs" tone="tertiary" />);
    const first = within(screen.getByRole('list', { name: 'Kinds' })).getByText('http');
    expect(first.className).toMatch(/size-xs/);
    expect(first.className).toMatch(/tone-tertiary/);
  });
});
