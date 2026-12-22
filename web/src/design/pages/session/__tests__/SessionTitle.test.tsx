// The session's title row: a title that is the fallback `session <short id>` keeps only the id tag's copy button.
import { describe, expect, it } from 'vitest';
import { render, screen } from '@testing-library/react';
import { SessionTitle, clockWords } from '../SessionHead';

const ID = 'store-east.8bb0d402-1111-4222-8333-444455556666';

describe('SessionTitle', () => {
  it('no label: the title is the short id, the tag only its copy button (the figure once)', () => {
    Object.assign(navigator, { clipboard: { writeText: () => Promise.resolve() } });
    const { container } = render(<SessionTitle id={ID} state="idle" />);
    expect(screen.getByRole('heading', { level: 1 }).textContent).toBe('session 8bb0d402');
    expect(screen.getByRole('button', { name: `Copy ${ID}` })).toBeTruthy();
    expect(container.textContent!.match(/8bb0d402/g)).toHaveLength(1);
  });

  it('a label: the title is the label, the tag stamps the short id', () => {
    const { container } = render(<SessionTitle id={ID} label="support-main" state="idle" />);
    expect(screen.getByRole('heading', { level: 1 }).textContent).toBe('support-main');
    expect(container.textContent).toContain('8bb0d402');
  });
});

describe('the session clock in the head', () => {
  it('says how far it runs ahead, and nothing at zero', () => {
    expect(clockWords(86_400_000)).toBe('+1d');
    expect(clockWords(2 * 3_600_000)).toBe('+2h 00m');
    expect(clockWords(0)).toBeUndefined();
    expect(clockWords(undefined)).toBeUndefined();
  });
});
