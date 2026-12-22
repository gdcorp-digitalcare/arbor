// The page's head and its intro: the eyebrow, the title with its state, the
// verb at the right, the facts, the intro always shown whole as a quiet note
// (no look line, no More); the banner only when given.
import { describe, expect, it } from 'vitest';
import { render, screen, within } from '@testing-library/react';
import { PageHead, PageIntro } from '../PageHead';

describe('PageHead', () => {
  it('the eyebrow over the title and its state, the verb, the facts, the intro; no banner unless given', () => {
    const { container } = render(
      <PageHead eyebrow="Environment" title="Nodes" state={<span>Healthy</span>} actions={<button type="button">Do</button>} facts={<p>3 nodes</p>} intro={<PageIntro>A node is one running Arbor process.</PageIntro>} />,
    );
    const header = screen.getByRole('banner');
    const title = within(header).getByRole('heading', { level: 1, name: 'Nodes' });
    expect(title.parentElement!.previousElementSibling!.textContent).toBe('Environment');
    expect(within(header).getByText('Healthy')).toBeTruthy();
    expect(within(header).getByRole('button', { name: 'Do' })).toBeTruthy();
    expect(within(header).getByText('3 nodes')).toBeTruthy();
    expect(within(header).getByText('A node is one running Arbor process.')).toBeTruthy();
    expect(container.querySelector('[class*="banner"]')).toBeNull();
  });

  it('the banner slot renders only when given, hidden from assistive tech', () => {
    const { container } = render(<PageHead eyebrow="App" title="care" banner={<svg data-testid="art" />} />);
    const banner = container.querySelector('[class*="banner"]')!;
    expect(banner.getAttribute('aria-hidden')).toBe('true');
    expect(within(banner as HTMLElement).getByTestId('art')).toBeTruthy();
  });
});

describe('PageIntro', () => {
  it('a note in the normal ink, shown whole: no "What to look for", no More, nothing clamped', () => {
    const lead = `${'A long sentence about what this page is. '.repeat(8)}`.trim();
    render(<PageIntro>{lead}</PageIntro>);
    const note = screen.getByRole('note');
    expect(note.textContent).toBe(lead);
    expect(screen.queryByText(/What to look for/)).toBeNull();
    expect(within(note).queryByRole('button')).toBeNull();
    const p = within(note).getByText(lead);
    expect(p.className).not.toMatch(/tertiary|secondary|truncate/);
    expect(p.className).toMatch(/tone-primary/);
    expect(note.querySelector('[class*="folded"]')).toBeNull();
  });

  it('its glyph is decoration, hidden from assistive tech', () => {
    render(<PageIntro>Only the lead.</PageIntro>);
    const note = screen.getByRole('note');
    expect(note.querySelector('svg')!.closest('[aria-hidden="true"]')).not.toBeNull();
  });
});
