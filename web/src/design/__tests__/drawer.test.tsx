// The Drawer's composition (docs/2026-11-07-design-console-pages.md §2, "drawers share one
// layout"): the frame (a modal dialog named by its head's title, Escape, the
// scrim and the close shut it), the head (the kind as an eyebrow, the title,
// the id tag, the state, Open page, the tabs at its foot), the body's sections
// (facts, figures, a list, a document) and the foot, the one place with verbs.
import { describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, within } from '@testing-library/react';
import {
  Button, Drawer, DrawerBody, DrawerDocument, DrawerFact, DrawerFacts, DrawerFigures, DrawerFoot, DrawerForm, DrawerHead, DrawerList, DrawerSection, DrawerTabs,
  Figure, Status, Text,
} from '..';

function Whole({ onClose = () => {}, onTab = () => {}, onFork = () => {} }: { onClose?: () => void; onTab?: (v: string) => void; onFork?: () => void }) {
  return (
    <Drawer open onClose={onClose}>
      <DrawerHead kind="Step" title="Step 20" id="5f0c2e1a-9b7d-4c3e-8a21-7d4e9f1b2c30" state={<Status tone="warn">Held</Status>} page={{ href: '/s/1/ledger?step=20' }}>
        <DrawerTabs label="The step's view" value="commit" onChange={onTab} options={[{ value: 'commit', label: 'Commit' }, { value: 'trace', label: 'Trace' }]} />
      </DrawerHead>
      <DrawerBody>
        <DrawerSection title="Facts">
          <DrawerFacts>
            <DrawerFact name="Turn"><Text>turn 4</Text></DrawerFact>
            <DrawerFact name="Node"><Text>node-a</Text></DrawerFact>
          </DrawerFacts>
        </DrawerSection>
        <DrawerSection title="Figures">
          <DrawerFigures><Figure size="sm" label="Cost" value="$0.0042" /></DrawerFigures>
        </DrawerSection>
        <DrawerSection title="Sent" aside={<Text size="xs">2</Text>}>
          <DrawerList label="Sent"><li>reply → front</li><li>note → the outside</li></DrawerList>
        </DrawerSection>
        <DrawerDocument label="Arguments" value={{ order: 'A-20481' }} />
      </DrawerBody>
      <DrawerFoot label="Step actions" note="A fork is taken where a write ends.">
        <Button onClick={onFork}>Fork from here</Button>
        <Button>Keep as case…</Button>
      </DrawerFoot>
    </Drawer>
  );
}

describe('Drawer composition', () => {
  it('is a modal dialog named by the head title, the kind its eyebrow', () => {
    render(<Whole />);
    const dialog = screen.getByRole('dialog', { name: 'Step 20' });
    expect(dialog.getAttribute('aria-modal')).toBe('true');
    const head = dialog.querySelector('header')!;
    expect(within(head).getByText('Step')).toBeTruthy();
    expect(within(head).getByRole('heading', { name: 'Step 20' })).toBeTruthy();
  });

  it('the head carries the id tag as a copy control, the state, Open page and the close', () => {
    const onClose = vi.fn();
    Object.defineProperty(navigator, 'clipboard', { value: { writeText: vi.fn(() => Promise.resolve()) }, configurable: true });
    render(<Whole onClose={onClose} />);
    const head = screen.getByRole('dialog').querySelector('header')!;
    expect(within(head).getByRole('button', { name: /^Copy 5f0c2e1a/ })).toBeTruthy();
    expect(within(head).getByText('Held')).toBeTruthy();
    expect(within(head).getByRole('link', { name: 'Open page' }).getAttribute('href')).toBe('/s/1/ledger?step=20');
    fireEvent.click(within(head).getByRole('button', { name: 'Close' }));
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it('the tabs sit in the head, a Segmented', () => {
    const onTab = vi.fn();
    render(<Whole onTab={onTab} />);
    const head = screen.getByRole('dialog').querySelector('header')!;
    const tabs = within(head).getByRole('radiogroup', { name: "The step's view" });
    fireEvent.click(within(tabs).getByText('Trace'));
    expect(onTab).toHaveBeenCalledWith('trace');
  });

  it('the body holds the sections, each a region named by its label', () => {
    render(<Whole />);
    const dialog = screen.getByRole('dialog');
    const facts = within(dialog).getByRole('region', { name: 'Facts' });
    expect(Array.from(facts.querySelectorAll('dt')).map((d) => d.textContent)).toEqual(['Turn', 'Node']);
    expect(Array.from(facts.querySelectorAll('dd')).map((d) => d.textContent)).toEqual(['turn 4', 'node-a']);
    expect(within(within(dialog).getByRole('region', { name: 'Figures' })).getByRole('group', { name: 'Figures' })).toBeTruthy();
    expect(within(within(dialog).getByRole('region', { name: 'Sent' })).getAllByRole('listitem')).toHaveLength(2);
    expect(within(dialog).getByText('Arguments')).toBeTruthy();
  });

  it('the foot is the last part, its verbs one named group, its note under them', () => {
    const onFork = vi.fn();
    render(<Whole onFork={onFork} />);
    const dialog = screen.getByRole('dialog');
    const foot = dialog.querySelector('footer')!;
    expect(dialog.lastElementChild).toBe(foot);
    const verbs = within(foot).getByRole('group', { name: 'Step actions' });
    expect(within(verbs).getAllByRole('button').map((b) => b.textContent)).toEqual(['Fork from here', 'Keep as case…']);
    expect(within(foot).getByText('A fork is taken where a write ends.')).toBeTruthy();
    fireEvent.click(within(verbs).getByRole('button', { name: 'Fork from here' }));
    expect(onFork).toHaveBeenCalled();
    // the body holds no button of its own
    const body = dialog.querySelector('header')!.nextElementSibling!;
    expect(within(body as HTMLElement).queryAllByRole('button').filter((b) => !b.closest('[data-copied], [aria-label^="Copy"]'))).toEqual([]);
  });

  it('Escape and the scrim close it', () => {
    const onClose = vi.fn();
    const { container } = render(<Whole onClose={onClose} />);
    fireEvent.keyDown(document, { key: 'Escape' });
    fireEvent.click(container.ownerDocument.querySelector('[aria-hidden]')!);
    expect(onClose).toHaveBeenCalledTimes(2);
  });

  it('a form around the body and the foot: the foot submit submits it', () => {
    const onSubmit = vi.fn((e: { preventDefault: () => void }) => e.preventDefault());
    render(
      <Drawer open onClose={() => {}}>
        <DrawerHead kind="Draft" title="Publish the draft as r3" />
        <DrawerForm onSubmit={onSubmit}>
          <DrawerBody><DrawerSection><Text>Publishes 2 changes.</Text></DrawerSection></DrawerBody>
          <DrawerFoot><Button type="submit" variant="primary">Publish as r3</Button></DrawerFoot>
        </DrawerForm>
      </Drawer>,
    );
    fireEvent.click(screen.getByRole('button', { name: 'Publish as r3' }));
    expect(onSubmit).toHaveBeenCalledTimes(1);
  });

  it('the bare one: a head and one section of facts, no foot', () => {
    render(
      <Drawer open onClose={() => {}}>
        <DrawerHead kind="Node" title="node-a" />
        <DrawerBody><DrawerSection title="Facts"><DrawerFacts><DrawerFact name="Host"><Text>arbor-1</Text></DrawerFact></DrawerFacts></DrawerSection></DrawerBody>
      </Drawer>,
    );
    const dialog = screen.getByRole('dialog', { name: 'node-a' });
    expect(dialog.querySelector('footer')).toBeNull();
    expect(within(dialog).queryByRole('link', { name: 'Open page' })).toBeNull();
  });

  it('closed, nothing renders; a part outside a Drawer says so', () => {
    render(<Drawer open={false} onClose={() => {}}><DrawerHead kind="Node" title="node-a" /></Drawer>);
    expect(screen.queryByRole('dialog')).toBeNull();
    const spy = vi.spyOn(console, 'error').mockImplementation(() => {});
    expect(() => render(<DrawerFoot>x</DrawerFoot>)).toThrow(/part of a Drawer/);
    spy.mockRestore();
  });
});
