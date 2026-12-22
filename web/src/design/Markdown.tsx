/*
 * Markdown an app's author wrote (its README, its capability sheet), rendered
 * to React elements from marked's tokens, never to HTML: no
 * dangerouslySetInnerHTML anywhere, so what an author wrote cannot inject
 * markup. marked is the console's own dependency already (the lexer only; its
 * renderer is never called).
 *
 * The subset: paragraphs; headings, demoted to fit under the page's section
 * title (`from`: the level the author's first heading becomes, h3 by default,
 * every deeper one a level under, never past h6), drawn a step above the body
 * at most; bold, italic, strikethrough, inline code and code blocks; links
 * with an http, https or mailto address (any other a link's words alone; an
 * http link opens a new tab, rel noopener noreferrer); ordered and unordered
 * lists, a task item's box as a check or an empty box; blockquotes; tables;
 * rules and breaks. Anything else (raw HTML, an image, a token this does not
 * know) is its own text, shown as written.
 *
 * `inline` renders one line's inline formatting only (a sheet's one-line
 * summary in a row): no block wraps it, so it sits in the caller's Text.
 */
import { Fragment, useMemo, type ReactNode } from 'react';
import { Lexer, type Token, type Tokens } from 'marked';
import { cn } from './cn';
import s from './Markdown.module.css';

export interface MarkdownProps {
  /** The Markdown, as the author wrote it. */
  source: string;
  /** One line's inline formatting only, inside the caller's text (no paragraph, no blocks). */
  inline?: boolean;
  /** The heading level the author's first level becomes (3: an `#` is an h3 under the page's section h2). */
  from?: 3 | 4 | 5;
}

/** The tokens of a Markdown text; a text the lexer refuses is one paragraph of itself. */
export function tokensOf(source: string): Token[] {
  try {
    return new Lexer({ gfm: true }).lex(source);
  } catch {
    return [{ type: 'paragraph', raw: source, text: source, tokens: [{ type: 'text', raw: source, text: source }] } as Tokens.Paragraph];
  }
}

/** The tokens of one line's inline formatting. */
export function inlineTokensOf(source: string): Token[] {
  try {
    return new Lexer({ gfm: true }).inlineTokens(source);
  } catch {
    return [{ type: 'text', raw: source, text: source } as Tokens.Text];
  }
}

/** An address a link may carry: http, https or mailto; anything else (javascript:, data:, a relative path) is no link. */
export function safeHref(href: string): string | undefined {
  const h = href.trim();
  return /^(https?:\/\/|mailto:)/i.test(h) ? h : undefined;
}

export function Markdown({ source, inline = false, from = 3 }: MarkdownProps) {
  const tokens = useMemo(() => (inline ? inlineTokensOf(source) : tokensOf(source)), [source, inline]);
  // the shallowest heading the author used becomes `from`, so a README that starts at ## is not demoted twice
  const top = useMemo(() => Math.min(6, ...tokens.filter((t) => t.type === 'heading').map((t) => (t as Tokens.Heading).depth)), [tokens]);
  if (inline) return <span className={s.inline}>{tokens.map((t, i) => <Inline key={i} token={t} />)}</span>;
  return <div className={s.md}>{tokens.map((t, i) => <Block key={i} token={t} shift={from - top} />)}</div>;
}

/** A heading's element: its depth moved by the shift, between h3 and h6. */
function headingOf(depth: number, shift: number): 'h3' | 'h4' | 'h5' | 'h6' {
  const level = Math.max(3, Math.min(6, depth + shift));
  return `h${level}` as 'h3' | 'h4' | 'h5' | 'h6';
}

/** A token's raw text, for what this does not render: shown as written. */
const rawOf = (t: Token): string => ('raw' in t && typeof t.raw === 'string' ? t.raw : '');

function Block({ token: t, shift }: { token: Token; shift: number }): ReactNode {
  switch (t.type) {
    case 'space': return null;
    case 'paragraph': return <p>{inlines((t as Tokens.Paragraph).tokens ?? [])}</p>;
    // a tight list item's text: inline, no paragraph
    case 'text': {
      const tt = t as Tokens.Text;
      return <>{tt.tokens ? inlines(tt.tokens) : tt.text}</>;
    }
    case 'heading': {
      const h = t as Tokens.Heading;
      const H = headingOf(h.depth, shift);
      return <H>{inlines(h.tokens ?? [])}</H>;
    }
    case 'code': return <pre><code>{(t as Tokens.Code).text}</code></pre>;
    case 'blockquote': return <blockquote>{((t as Tokens.Blockquote).tokens ?? []).map((x, i) => <Block key={i} token={x} shift={shift} />)}</blockquote>;
    case 'list': {
      const l = t as Tokens.List;
      const items = l.items.map((it, i) => (
        <li key={i} className={cn(it.task && s.task)}>
          {it.task && <span className={s.box} data-checked={it.checked || undefined} role="img" aria-label={it.checked ? 'done' : 'not done'} />}
          {(it.tokens ?? []).filter((x) => x.type !== 'checkbox').map((x, j) => <Block key={j} token={x} shift={shift} />)}
        </li>
      ));
      return l.ordered ? <ol start={typeof l.start === 'number' && l.start !== 1 ? l.start : undefined}>{items}</ol> : <ul>{items}</ul>;
    }
    case 'table': {
      const tb = t as Tokens.Table;
      const align = (a: Tokens.TableCell['align']) => (a ? s[`align-${a}`] : undefined);
      return (
        <div className={s.tableWrap}>
          <table>
            <thead><tr>{tb.header.map((c, i) => <th key={i} scope="col" className={align(c.align)}>{inlines(c.tokens)}</th>)}</tr></thead>
            <tbody>{tb.rows.map((row, i) => <tr key={i}>{row.map((c, j) => <td key={j} className={align(c.align)}>{inlines(c.tokens)}</td>)}</tr>)}</tbody>
          </table>
        </div>
      );
    }
    case 'hr': return <hr />;
    // raw HTML, and whatever else: its own words, as written
    case 'html': return <p className={s.raw}>{rawOf(t)}</p>;
    default: return <p className={s.raw}>{rawOf(t)}</p>;
  }
}

function Inline({ token: t }: { token: Token }): ReactNode {
  switch (t.type) {
    case 'text': {
      const tt = t as Tokens.Text;
      return <>{tt.tokens ? inlines(tt.tokens) : tt.text}</>;
    }
    case 'escape': return <>{(t as Tokens.Escape).text}</>;
    case 'strong': return <strong>{inlines((t as Tokens.Strong).tokens ?? [])}</strong>;
    case 'em': return <em>{inlines((t as Tokens.Em).tokens ?? [])}</em>;
    case 'del': return <del>{inlines((t as Tokens.Del).tokens ?? [])}</del>;
    case 'codespan': return <code>{(t as Tokens.Codespan).text}</code>;
    case 'br': return <br />;
    case 'link': {
      const l = t as Tokens.Link;
      const body = inlines(l.tokens ?? []);
      const to = safeHref(l.href);
      if (!to) return <>{body}</>;
      return /^mailto:/i.test(to)
        ? <a href={to}>{body}</a>
        : <a href={to} target="_blank" rel="noopener noreferrer">{body}</a>;
    }
    // an image is its words: the console loads nothing an author points at
    case 'image': return <>{(t as Tokens.Image).text}</>;
    // inline HTML, and anything else: as written
    default: return <>{rawOf(t)}</>;
  }
}

const inlines = (tokens: readonly Token[]): ReactNode[] => tokens.map((t, i) => <Fragment key={i}><Inline token={t} /></Fragment>);
