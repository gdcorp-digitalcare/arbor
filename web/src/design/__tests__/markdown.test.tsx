// An author's Markdown as React elements, never HTML: the subset it renders
// (headings demoted under the page's section, paragraphs, emphasis, code, safe
// links, lists with task boxes, quotes, tables), and markup always as text.
import { describe, expect, it } from 'vitest';
import { render, screen, within } from '@testing-library/react';
import { Markdown, safeHref } from '../Markdown';

describe('Markdown', () => {
  it('renders the subset: headings demoted from h3, paragraphs, bold, italic, code, lists, quotes, tables, rules', () => {
    const md = [
      '# Title', '', 'A **bold** and *italic* and `code` line.', '', '## Part', '', '- one', '- two', '', '1. first', '2. second', '',
      '> quoted', '', '```', 'const x = 1;', '```', '', '| a | b |', '|---|--:|', '| 1 | 2 |', '', '---',
    ].join('\n');
    const { container } = render(<Markdown source={md} />);
    expect(screen.getByRole('heading', { level: 3, name: 'Title' })).toBeTruthy();
    expect(screen.getByRole('heading', { level: 4, name: 'Part' })).toBeTruthy();
    expect(container.querySelector('strong')!.textContent).toBe('bold');
    expect(container.querySelector('em')!.textContent).toBe('italic');
    expect(container.querySelector('p code')!.textContent).toBe('code');
    expect(container.querySelector('ul')!.children).toHaveLength(2);
    expect(container.querySelector('ol')!.children).toHaveLength(2);
    expect(container.querySelector('blockquote')!.textContent).toBe('quoted');
    expect(container.querySelector('pre code')!.textContent).toBe('const x = 1;');
    const table = screen.getByRole('table');
    expect(within(table).getAllByRole('columnheader').map((h) => h.textContent)).toEqual(['a', 'b']);
    expect(within(table).getAllByRole('cell').map((c) => c.textContent)).toEqual(['1', '2']);
    expect(container.querySelector('hr')).not.toBeNull();
  });

  it('a README that starts at ## is not demoted twice: its first level is h3', () => {
    render(<Markdown source={'## Top\n\n### Under'} />);
    expect(screen.getByRole('heading', { level: 3, name: 'Top' })).toBeTruthy();
    expect(screen.getByRole('heading', { level: 4, name: 'Under' })).toBeTruthy();
  });

  it('links: http and https open a new tab with noopener, mailto stays, anything else is its words alone', () => {
    render(<Markdown source={'[web](https://example.com) [mail](mailto:a@b.c) [bad](javascript:alert(1)) [rel](/v1/x)'} />);
    const web = screen.getByRole('link', { name: 'web' });
    expect(web.getAttribute('href')).toBe('https://example.com');
    expect(web.getAttribute('target')).toBe('_blank');
    expect(web.getAttribute('rel')).toBe('noopener noreferrer');
    expect(screen.getByRole('link', { name: 'mail' }).getAttribute('target')).toBeNull();
    expect(screen.queryByRole('link', { name: 'bad' })).toBeNull();
    expect(screen.queryByRole('link', { name: 'rel' })).toBeNull();
    expect(screen.getByText(/bad/)).toBeTruthy();
    expect(safeHref(' HTTPS://x.y ')).toBe('HTTPS://x.y');
    expect(safeHref('data:text/html,hi')).toBeUndefined();
  });

  it('script and HTML are text, never markup; an image is its words and loads nothing', () => {
    const md = 'Hi <img src=x onerror="alert(1)"> there\n\n<script>alert(2)</script>\n\n<div onclick="x()">block</div>\n\n![a cat](https://example.com/cat.png)';
    const { container } = render(<Markdown source={md} />);
    expect(container.querySelector('img, script, div[onclick]')).toBeNull();
    expect(container.textContent).toContain('<img src=x onerror="alert(1)">');
    expect(container.textContent).toContain('<script>alert(2)</script>');
    expect(container.textContent).toContain('<div onclick="x()">block</div>');
    expect(container.textContent).toContain('a cat');
  });

  it('a task item carries its box, checked or not', () => {
    const { container } = render(<Markdown source={'- [x] done\n- [ ] not yet'} />);
    expect(screen.getByRole('img', { name: 'done' })).toBeTruthy();
    expect(screen.getByRole('img', { name: 'not done' })).toBeTruthy();
    expect(container.querySelectorAll('li')[0]!.textContent).toBe('done');
  });

  it('inline: one line\'s formatting with no block around it', () => {
    const { container } = render(<p><Markdown source={'uses `docs/x.md` and **bold** <b>no</b>'} inline /></p>);
    expect(container.querySelector('p > span > code')!.textContent).toBe('docs/x.md');
    expect(container.querySelector('p p, p div')).toBeNull();
    expect(container.querySelector('b')).toBeNull();
    expect(container.textContent).toContain('<b>no</b>');
  });
});
