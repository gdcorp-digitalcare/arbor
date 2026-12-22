// The kit's Tabs: a tablist of buttons, one in the tab order (roving
// tabindex), the arrow keys and Home and End moving and choosing, each tab its
// count and its hazard mark; the panel named by its tab.
import { describe, expect, it } from 'vitest';
import { useState } from 'react';
import { fireEvent, render, screen, within } from '@testing-library/react';
import { TabPanel, Tabs, type TabItem } from '../Tabs';

const ITEMS: TabItem[] = [
  { value: 'a', label: 'Alpha', count: 3 },
  { value: 'b', label: 'Beta', hazard: '1 thing to fix' },
  { value: 'c', label: 'Gamma' },
];

function Harness() {
  const [v, setV] = useState('a');
  return (
    <>
      <Tabs label="Sections" id="t" items={ITEMS} value={v} onChange={setV} />
      <TabPanel id="t" value={v}>{`panel ${v}`}</TabPanel>
    </>
  );
}

describe('Tabs', () => {
  it('is a named tablist; the chosen tab selected and alone in the tab order; the panel named by it', () => {
    render(<Harness />);
    const list = screen.getByRole('tablist', { name: 'Sections' });
    const tabs = within(list).getAllByRole('tab');
    expect(tabs.map((t) => [t.getAttribute('aria-selected'), t.getAttribute('tabindex')])).toEqual([['true', '0'], ['false', '-1'], ['false', '-1']]);
    const panel = screen.getByRole('tabpanel');
    expect(panel.getAttribute('aria-labelledby')).toBe(tabs[0]!.id);
    expect(tabs[0]!.getAttribute('aria-controls')).toBe(panel.id);
    expect(within(tabs[0]!).getByText('3')).toBeTruthy();
    expect(within(tabs[1]!).getByText('1 thing to fix')).toBeTruthy();
  });

  it('a click chooses; the arrow keys move and choose, wrapping; Home and End go to the ends; focus follows', () => {
    render(<Harness />);
    const tab = (name: string) => screen.getByRole('tab', { name: new RegExp(`^${name}`) });
    fireEvent.click(tab('Gamma'));
    expect(screen.getByRole('tabpanel').textContent).toBe('panel c');
    fireEvent.keyDown(tab('Gamma'), { key: 'ArrowRight' });
    expect(tab('Alpha').getAttribute('aria-selected')).toBe('true');
    expect(document.activeElement).toBe(tab('Alpha'));
    fireEvent.keyDown(tab('Alpha'), { key: 'ArrowLeft' });
    expect(tab('Gamma').getAttribute('aria-selected')).toBe('true');
    fireEvent.keyDown(tab('Gamma'), { key: 'Home' });
    expect(tab('Alpha').getAttribute('aria-selected')).toBe('true');
    fireEvent.keyDown(tab('Alpha'), { key: 'End' });
    expect(screen.getByRole('tabpanel').textContent).toBe('panel c');
  });
});
