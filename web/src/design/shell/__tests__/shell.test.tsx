// The shell's components as an operator meets them: the frame and what it
// tells a page, the rail's collapse and grip, the bar's vitals and drawer
// toggle, the breadcrumb's switchers and its up control.
import { afterEach, describe, expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen, within } from '@testing-library/react';
import { Bar } from '../Bar';
import { Breadcrumb, type Crumb } from '../Breadcrumb';
import { Rail, type RailProps, type Vital } from '../Rail';
import { Shell } from '../Shell';
import { useShell } from '../context';
import { RAIL_MAX, RAIL_MIN } from '../state';

const you = { audience: 'employee', subject: 'local' };
const vitals: Vital[] = [{ name: 'Spend', value: '$0.0023' }, { name: 'Held', value: '1 call', tone: 'warn' }];
const items = [
  { label: 'Actors', href: '#actors', current: true },
  { label: 'Conversation', href: '#conversation', count: 3 },
];

function railProps(over: Partial<Omit<RailProps, 'onToggle' | 'onResize'>> = {}) {
  return { items, collapsed: false, width: 240, ...over, onToggle: vi.fn<() => void>(), onResize: vi.fn<(width: number) => void>() };
}

function PageHeader() {
  const { current, collapsed } = useShell();
  return <h1>{collapsed ? `closed: ${current}` : 'open'}</h1>;
}

describe('Shell', () => {
  it('frames the bar, the rail and the page, and tells the page the current item and the collapse', () => {
    const { rerender } = render(<Shell bar={<Bar crumbs={[{ label: 'local' }]} you={you} />} rail={<Rail {...railProps()} />} current="Actors"><PageHeader /></Shell>);
    expect(screen.getByRole('banner')).toBeTruthy();
    expect(screen.getByRole('main').textContent).toBe('open');
    expect(screen.getByRole('navigation', { name: 'Level navigation' })).toBeTruthy();
    rerender(<Shell bar={<Bar crumbs={[{ label: 'local' }]} you={you} />} rail={<Rail {...railProps({ collapsed: true })} />} current="Actors" collapsed><PageHeader /></Shell>);
    expect(screen.getByRole('heading').textContent).toBe('closed: Actors');
  });

  it('outside a shell a page reads nothing current and nothing collapsed', () => {
    render(<PageHeader />);
    expect(screen.getByRole('heading').textContent).toBe('open');
  });

  it('sets --rail-width from the width it is given, and nothing without one', () => {
    const { container, rerender } = render(<Shell bar={null} rail={<Rail {...railProps()} />} railWidth={280}>x</Shell>);
    expect((container.firstElementChild as HTMLElement).style.getPropertyValue('--rail-width')).toBe('280px');
    rerender(<Shell bar={null}>x</Shell>);
    expect((container.firstElementChild as HTMLElement).style.getPropertyValue('--rail-width')).toBe('');
  });

  it('the drawer: closed by default, opened by the bar toggle, closed by Escape and by a choice in it', () => {
    const { container } = render(<Shell bar={<Bar crumbs={[{ label: 'local' }]} you={you} />} rail={<Rail {...railProps()} />}>x</Shell>);
    const frame = () => container.querySelector('[data-drawer]')!.getAttribute('data-drawer');
    const toggle = screen.getByRole('button', { name: 'Open navigation' });
    expect(frame()).toBe('closed');
    expect(toggle.getAttribute('aria-expanded')).toBe('false');
    fireEvent.click(toggle);
    expect(frame()).toBe('open');
    expect(screen.getByRole('button', { name: 'Close navigation' }).getAttribute('aria-controls')).toBeTruthy();
    fireEvent.keyDown(document, { key: 'Escape' });
    expect(frame()).toBe('closed');
    fireEvent.click(screen.getByRole('button', { name: 'Open navigation' }));
    fireEvent.click(screen.getByRole('link', { name: /^Conversation/ }));
    expect(frame()).toBe('closed');
  });

  it('no rail, no drawer toggle', () => {
    render(<Shell bar={<Bar crumbs={[{ label: 'local' }]} you={you} />}>x</Shell>);
    expect(screen.queryByRole('button', { name: 'Open navigation' })).toBeNull();
  });
});

describe('Rail', () => {
  it('draws the nav with the current item, no vitals, and the theme switch in its foot', () => {
    render(<Rail {...railProps({ head: 'in support · 3 live sessions' })} />);
    const nav = screen.getByRole('navigation');
    expect(within(nav).getByRole('link', { name: 'Actors' }).getAttribute('aria-current')).toBe('page');
    expect(within(nav).getByRole('link', { name: /^Conversation/ }).getAttribute('aria-current')).toBeNull();
    expect(screen.queryByLabelText('Vitals')).toBeNull();
    const theme = screen.getByRole('radiogroup', { name: 'Theme' });
    expect(nav.compareDocumentPosition(theme) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  it('sets more of the level under the nav when given it', () => {
    render(<Rail {...railProps()}><p>Revision r2</p></Rail>);
    const extra = screen.getByText('Revision r2');
    expect(screen.getByRole('navigation').compareDocumentPosition(extra) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  it('the collapse control toggles', () => {
    const p = railProps();
    render(<Rail {...p} />);
    const t = screen.getByRole('button', { name: 'Collapse the rail' });
    expect(t.getAttribute('aria-expanded')).toBe('true');
    fireEvent.click(t);
    expect(p.onToggle).toHaveBeenCalledOnce();
  });

  it('collapsed, it keeps only the toggle (no grip)', () => {
    render(<Rail {...railProps({ collapsed: true })} />);
    expect(screen.getByRole('button', { name: 'Expand the rail' }).getAttribute('aria-expanded')).toBe('false');
    expect(screen.queryByRole('separator')).toBeNull();
  });

  it('the grip: a vertical separator; arrows by 16, Home and End to the bounds, Enter collapses', () => {
    const p = railProps({ width: 300 });
    render(<Rail {...p} />);
    const grip = screen.getByRole('separator', { name: 'Resize the rail' });
    expect(grip.getAttribute('aria-orientation')).toBe('vertical');
    expect(grip.getAttribute('aria-valuenow')).toBe('300');
    expect(grip.getAttribute('aria-valuemin')).toBe(String(RAIL_MIN));
    expect(grip.getAttribute('aria-valuemax')).toBe(String(RAIL_MAX));
    fireEvent.keyDown(grip, { key: 'ArrowRight' });
    fireEvent.keyDown(grip, { key: 'ArrowLeft' });
    fireEvent.keyDown(grip, { key: 'Home' });
    fireEvent.keyDown(grip, { key: 'End' });
    expect(p.onResize.mock.calls.map((c) => c[0])).toEqual([316, 284, RAIL_MIN, RAIL_MAX]);
    fireEvent.keyDown(grip, { key: 'Enter' });
    expect(p.onToggle).toHaveBeenCalledOnce();
  });

  it('an arrow at a bound stays at the bound', () => {
    const p = railProps({ width: RAIL_MAX });
    render(<Rail {...p} />);
    fireEvent.keyDown(screen.getByRole('separator'), { key: 'ArrowRight' });
    expect(p.onResize).toHaveBeenCalledWith(RAIL_MAX);
  });

  it('a pointer drag reports the new width, clamped', () => {
    const p = railProps({ width: 300 });
    render(<Rail {...p} />);
    const grip = screen.getByRole('separator');
    fireEvent.pointerDown(grip, { button: 0, clientX: 300 });
    fireEvent.pointerMove(document, { clientX: 340 });
    fireEvent.pointerMove(document, { clientX: 900 });
    fireEvent.pointerUp(document);
    fireEvent.pointerMove(document, { clientX: 100 });
    expect(p.onResize.mock.calls.map((c) => c[0])).toEqual([340, RAIL_MAX]);
  });
});

describe('Bar', () => {
  it('shows the vitals only while the rail is collapsed', () => {
    const { rerender } = render(<Bar crumbs={[{ label: 'local' }]} you={you} vitals={vitals} railToggle={{ collapsed: false, onToggle: () => {} }} />);
    expect(screen.queryByLabelText('Vitals')).toBeNull();
    rerender(<Bar crumbs={[{ label: 'local' }]} you={you} vitals={vitals} railToggle={{ collapsed: true, onToggle: () => {} }} />);
    expect(screen.getByLabelText('Vitals').textContent).toContain('1 call');
  });

  it('reads the collapse from the shell when it has no toggle of its own', () => {
    render(<Shell collapsed bar={<Bar crumbs={[{ label: 'local' }]} you={you} vitals={vitals} />} rail={<Rail {...railProps({ collapsed: true })} />}>x</Shell>);
    expect(within(screen.getByRole('banner')).getByLabelText('Vitals')).toBeTruthy();
  });

  it('its rail toggle and the default trigger call back', () => {
    const onToggle = vi.fn();
    const onOpen = vi.fn();
    render(<Bar crumbs={[{ label: 'local' }]} you={you} onOpen={onOpen} railToggle={{ collapsed: false, onToggle }} />);
    fireEvent.click(screen.getByRole('button', { name: 'Collapse the rail' }));
    fireEvent.click(screen.getByRole('button', { name: 'Open the palette' }));
    expect(onToggle).toHaveBeenCalledOnce();
    expect(onOpen).toHaveBeenCalledOnce();
  });
});

describe('Breadcrumb', () => {
  const apps: Crumb = {
    label: 'support',
    href: '#support',
    switcher: { kind: 'list', title: 'Apps', items: [{ label: 'support', href: '#support', current: true }, { label: 'cairn', href: '#cairn' }, { label: 'rpg', href: '#rpg' }] },
  };

  it('marks the last crumb as the location and links the others', () => {
    render(<Breadcrumb crumbs={[{ label: 'local', href: '#local' }, { label: 'support' }]} />);
    expect(screen.getByRole('link', { name: 'local' }).getAttribute('href')).toBe('#local');
    expect(screen.getByText('support').getAttribute('aria-current')).toBe('location');
  });

  it('a list switcher opens on click, focuses the current item, moves with the arrows and closes on Escape', () => {
    render(<Breadcrumb crumbs={[{ label: 'local', href: '#local' }, apps, { label: 'support-main' }]} />);
    const trigger = screen.getByRole('button', { name: 'Switch from support' });
    expect(trigger.getAttribute('aria-expanded')).toBe('false');
    expect(screen.queryByRole('menu')).toBeNull();
    fireEvent.click(trigger);
    expect(trigger.getAttribute('aria-expanded')).toBe('true');
    const menu = screen.getByRole('menu');
    const opts = within(menu).getAllByRole('menuitemradio');
    expect(opts.map((o) => o.getAttribute('aria-checked'))).toEqual(['true', 'false', 'false']);
    expect(document.activeElement).toBe(opts[0]);
    fireEvent.keyDown(menu, { key: 'ArrowDown' });
    expect(document.activeElement).toBe(opts[1]);
    fireEvent.keyDown(menu, { key: 'End' });
    expect(document.activeElement).toBe(opts[2]);
    fireEvent.keyDown(menu, { key: 'ArrowDown' });
    expect(document.activeElement).toBe(opts[0]);
    fireEvent.keyDown(menu, { key: 'ArrowUp' });
    expect(document.activeElement).toBe(opts[2]);
    fireEvent.keyDown(menu, { key: 'Home' });
    expect(document.activeElement).toBe(opts[0]);
    fireEvent.keyDown(menu, { key: 'Escape' });
    expect(screen.queryByRole('menu')).toBeNull();
    expect(document.activeElement).toBe(trigger);
  });

  it('a list switcher closes on a click outside and on a choice', () => {
    render(<div><Breadcrumb crumbs={[apps]} /><button type="button">elsewhere</button></div>);
    fireEvent.click(screen.getByRole('button', { name: 'Switch from support' }));
    fireEvent.pointerDown(screen.getByRole('button', { name: 'elsewhere' }));
    expect(screen.queryByRole('menu')).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: 'Switch from support' }));
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'support' }));
    expect(screen.queryByRole('menu')).toBeNull();
  });

  it('a crumb with a switcher and no href is one button', () => {
    render(<Breadcrumb crumbs={[{ ...apps, href: undefined }]} />);
    const b = screen.getByRole('button', { name: 'support' });
    expect(b.getAttribute('aria-haspopup')).toBe('menu');
    act(() => { fireEvent.click(b); });
    expect(screen.getByRole('menu')).toBeTruthy();
  });

  it('forceOpen shows a list open without taking focus (stories only)', () => {
    render(<Breadcrumb crumbs={[{ label: 'local', href: '#local' }, apps]} forceOpen={1} />);
    expect(screen.getByRole('menu')).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Switch from support' }).getAttribute('aria-expanded')).toBe('true');
    expect(document.activeElement).toBe(document.body);
  });

  it('a search switcher shows the glyph and calls onOpen', () => {
    const onOpen = vi.fn();
    render(<Breadcrumb crumbs={[apps, { label: 'support-main', switcher: { kind: 'search', placeholder: 'Find a session in support', onOpen } }]} />);
    const b = screen.getByRole('button', { name: 'support-main' });
    expect(b.getAttribute('aria-haspopup')).toBe('dialog');
    expect(b.querySelector('svg')).not.toBeNull();
    fireEvent.click(b);
    expect(onOpen).toHaveBeenCalledOnce();
  });

  it('the up control leads to the nearest crumb before the last that has an href, named with its label (the narrow trail: ‹ support)', () => {
    render(<Breadcrumb crumbs={[{ label: 'local', href: '#local' }, apps, { label: <b>support-main</b>, name: 'support-main' }]} />);
    const up = screen.getByRole('link', { name: 'Up to support' });
    expect(up.getAttribute('href')).toBe('#support');
    expect(up.textContent).toBe('support');
  });

  it('the narrow trail: the root\'s short form before the way up, unless the way up is the root; no way up, no narrow trail', () => {
    const root: Crumb = { label: 'local', href: '#local', short: <i>dot</i> };
    const { container, unmount } = render(<Breadcrumb crumbs={[root, { label: 'Apps', href: '#apps' }, { label: 'support' }]} />);
    const nav = screen.getByRole('navigation', { name: 'Where you are' });
    expect(nav.hasAttribute('data-up')).toBe(true);
    expect(container.querySelector('i')!.textContent).toBe('dot');
    expect(screen.getByRole('link', { name: 'Up to Apps' }).textContent).toBe('Apps');
    unmount();
    const second = render(<Breadcrumb crumbs={[root, { label: 'Apps' }]} />);
    expect(second.container.querySelector('i')).toBeNull();
    expect(screen.getByRole('link', { name: 'Up to local' })).toBeTruthy();
    second.unmount();
    render(<Breadcrumb crumbs={[{ label: 'local' }]} />);
    expect(screen.getByRole('navigation', { name: 'Where you are' }).hasAttribute('data-up')).toBe(false);
    expect(screen.queryByRole('link')).toBeNull();
  });

  describe('a trail wider than the bar folds', () => {
    afterEach(() => vi.restoreAllMocks());
    /** jsdom lays nothing out: the bar is `bar` wide, each crumb `each`, so the trail's natural width is each times its crumbs. */
    const layout = (bar: number, each: number) => {
      vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockImplementation(function (this: HTMLElement) { return this.tagName === 'NAV' ? bar : 0; });
      vi.spyOn(HTMLElement.prototype, 'scrollWidth', 'get').mockImplementation(function (this: HTMLElement) { return this.tagName === 'OL' ? each * this.children.length : 0; });
    };
    const trail: Crumb[] = [
      { label: 'local', href: '#local' }, { label: 'Apps', href: '#apps' }, { label: 'support', href: '#support' },
      { label: 'Sessions', href: '#sessions' }, { label: 'session 0ee431f0', href: '#session' }, { label: 'Ledger' },
    ];
    const names = () => Array.from(screen.getByRole('navigation', { name: 'Where you are' }).querySelectorAll('ol > li')).map((li) => li.textContent);

    it('when it does not fit the middle crumbs become one … crumb whose menu lists them; the first and the last two stay whole', () => {
      layout(500, 150);
      render(<Breadcrumb crumbs={trail} />);
      expect(names()).toEqual(['local', '…', 'session 0ee431f0', 'Ledger']);
      const more = screen.getByRole('button', { name: 'Earlier levels' });
      fireEvent.click(more);
      const menu = screen.getByRole('menu', { name: 'Switch from earlier levels' });
      expect(within(menu).getAllByRole('menuitemradio').map((a) => [a.textContent, a.getAttribute('href')])).toEqual([['Apps', '#apps'], ['support', '#support'], ['Sessions', '#sessions']]);
    });

    it('too wide even folded, the first crumb is its mark', () => {
      layout(500, 150);
      render(<Breadcrumb crumbs={[{ ...trail[0]!, short: <i>dot</i> }, ...trail.slice(1)]} />);
      expect(names()).toEqual(['dot', '…', 'session 0ee431f0', 'Ledger']);
    });

    it('when the folded trail fits the first crumb keeps its name', () => {
      layout(650, 150);
      render(<Breadcrumb crumbs={[{ ...trail[0]!, short: <i>dot</i> }, ...trail.slice(1)]} />);
      expect(names()).toEqual(['local', '…', 'session 0ee431f0', 'Ledger']);
    });

    it('when it fits nothing folds', () => {
      layout(1000, 150);
      render(<Breadcrumb crumbs={trail} />);
      expect(names()).toEqual(['local', 'Apps', 'support', 'Sessions', 'session 0ee431f0', 'Ledger']);
      expect(screen.queryByRole('button', { name: 'Earlier levels' })).toBeNull();
    });

    it('a trail of three or fewer has nothing to fold', () => {
      layout(100, 150);
      render(<Breadcrumb crumbs={trail.slice(3)} />);
      expect(names()).toEqual(['Sessions', 'session 0ee431f0', 'Ledger']);
    });
  });
});
