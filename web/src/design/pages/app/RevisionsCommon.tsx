/*
 * What the Revisions section's pages share (docs/2026-11-07-design-console-pages.md §3.7.4): the
 * head, the kit's PageHead (the eyebrow, the title and its marks, the verbs at
 * the title row's right, one fact line in the sentence's face, the
 * publisher's note, the page's intro), the verbs' stand-in, the change guide's
 * prompts for a coding agent (stageSteps), and the
 * draft's two light forms, Publish and Discard (a drawer's body and foot, the
 * verb in the foot), which the list and the draft's page both carry.
 */
import { useState, type ReactNode } from 'react';
import { ActionBar, Button, Cyanotype, DrawerBody, DrawerFoot, DrawerForm, DrawerSection, Field, PageHead as KitPageHead, PageIntro, Text, TextInput, type ChangeStep } from '../..';
import type { PageKey } from '../../figure/plates';
import { Check, Trash } from '../../icons';
import { href, routes } from '../../console/paths';
import type { RevisionsVerbRoute } from '../../data/revisionsViews';
import s from './Revisions.module.css';

/** A verb's stand-in until it is wired: logs what it would call. */
export function would(route: string, what: string, args: Record<string, unknown> = {}) {
  console.info(`[console] ${what} → ${route}`, args);
}

/** The drawer a page has open, by its `?peek=`. */
export const PEEK = 'peek';

/** The section's addresses under an app. */
export const revisionsRoutes = {
  list: (app: string) => routes.appPage(app, 'revisions'),
  revision: (app: string, n: string) => routes.appPage(app, `revisions/${encodeURIComponent(n)}`),
  releases: (app: string) => routes.appPage(app, 'revisions/releases'),
  release: (app: string, v: string) => routes.appPage(app, `revisions/releases/${encodeURIComponent(v)}`),
};

/** The head, the kit's: the page's plate, the eyebrow, the title and its marks, the verbs at the title row's right, the fact line and the note, the intro. */
export function PageHead({ plate, eyebrow, title, marks, facts, note, intro, actions, actionsLabel }: {
  /** The page whose cyanotype plate is the head's accent (figure/plates.ts). */
  plate: PageKey;
  eyebrow: string;
  title: ReactNode;
  /** Beside the title: a state, the release's tag, the ingresses. */
  marks?: ReactNode;
  /** The fact line's parts. */
  facts: ReactNode;
  /** The publisher's note, a quiet line under the facts. */
  note?: string;
  /** What the page is, in a sentence or two (docs/2026-11-07-design-console-pages.md §2, owner review 2026-11-10). */
  intro?: ReactNode;
  actions?: ReactNode;
  actionsLabel?: string;
}) {
  return (
    <KitPageHead
      eyebrow={eyebrow}
      title={title}
      state={marks}
      actions={actions ? <ActionBar label={actionsLabel ?? 'Actions'}>{actions}</ActionBar> : undefined}
      facts={<>
        <Text as="p" tone="secondary"><Parts>{facts}</Parts></Text>
        {note && <Text as="p" tone="tertiary">“{note}”</Text>}
      </>}
      intro={intro !== undefined ? <PageIntro>{intro}</PageIntro> : undefined}
      banner={<Cyanotype page={plate} />}
    />
  );
}

/** The tail every prompt for a coding agent carries: the CLI from the project, its docs first, and a report. */
export const VIA_CLI = 'Use the Arbor CLI from the app\'s project directory: read `arbor docs get docs/agent.md` first, and tell me what changed.';

/**
 * How a revisioned key is changed, as the change guide's steps: stage it into
 * the draft (`arbor settings set`), review the draft, publish it as the next
 * revision (or discard it); each a prompt for a coding agent with its command.
 */
export function stageSteps(app: string, env: string, key: string = '<key>', value: string = '<value>'): ChangeStep[] {
  return [
    {
      what: 'Stage the change into the draft: nothing changes for any session until the draft is published.',
      prompt: `In the Arbor app ${app}, stage ${key} = ${value} into the draft for the ${env} environment, without publishing it. ${VIA_CLI}`,
      command: `arbor settings set ${key}=${value} --env ${env}`,
    },
    {
      what: 'Review what publishing the draft would change, and what blocks or warns.',
      prompt: `In the Arbor app ${app}, show me the review of the ${env} environment's draft: each change, and anything that blocks or warns. ${VIA_CLI}`,
      command: `arbor draft review --env ${env}`,
    },
    {
      what: 'Publish it as the next revision (the Publish button here does the same); latest moves to it, and sessions already open keep theirs. Or discard it.',
      prompt: `In the Arbor app ${app}, publish the ${env} environment's draft as the next revision with a one-line note on what it is for. ${VIA_CLI}`,
      command: `arbor draft publish --env ${env} --note "<what it is for>"`,
    },
  ];
}

/** A value inside the fact line's sentence: its own face and ink at medium weight, never the mono. */
export function Fact({ children }: { children: ReactNode }) {
  return <Text tone="secondary" weight="medium">{children}</Text>;
}

/** A value's parts on one line with a middot between them; a part that starts a line has its middot clipped. */
export function Parts({ children }: { children: ReactNode }) {
  return <span className={s.parts}><span className={s.partsIn}>{children}</span></span>;
}

/** An in-page link to a console route. */
export function RouteLink({ to, children, label }: { to: string; children: ReactNode; label?: string }) {
  return <a className={s.inlineLink} href={href(to)} aria-label={label}>{children}</a>;
}

/** The draft's verbs as the action bar's buttons: Publish (the page's one primary) and Discard (quiet, a danger). */
export function DraftVerbs({ next, blocked, onPublish, onDiscard }: { next: string; blocked: boolean; onPublish: () => void; onDiscard: () => void }) {
  return (
    <>
      <Button variant="primary" icon={Check} onClick={onPublish} disabled={blocked}>Publish as {next}</Button>
      <Button danger icon={Trash} onClick={onDiscard}>Discard</Button>
    </>
  );
}

/** Publish's light form: a note, or nothing; the verb, in the foot, says the revision it mints. */
export function PublishForm({ app, next, changes, route, onDone }: { app: string; next: string; changes: number; route: RevisionsVerbRoute; onDone: () => void }) {
  const [note, setNote] = useState('');
  return (
    <DrawerForm label="Publish" onSubmit={(e) => {
      e.preventDefault();
      // TODO: draft.publish
      would(route, 'publish the draft', { app, ...(note.trim() ? { note: note.trim() } : {}) });
      onDone();
    }}>
      <DrawerBody>
        <DrawerSection>
          <Text as="p" tone="secondary">Publishes the draft's {changes} {changes === 1 ? 'change' : 'changes'} as <Text weight="medium">{next}</Text>. Sessions already open keep the revision they pinned.</Text>
        </DrawerSection>
        <DrawerSection>
          <Field label="Note" hint="Optional: what this revision is for, in a line.">
            <TextInput value={note} onChange={(e) => setNote(e.target.value)} placeholder="tighten triage prompt" />
          </Field>
        </DrawerSection>
      </DrawerBody>
      <DrawerFoot label="Publish actions"><Button type="submit" variant="primary">Publish as {next}</Button></DrawerFoot>
    </DrawerForm>
  );
}

/** Discard's confirmation: one choice. */
export function DiscardForm({ app, changes, route, onDone }: { app: string; changes: number; route: RevisionsVerbRoute; onDone: () => void }) {
  return (
    <DrawerForm label="Discard" onSubmit={(e) => {
      e.preventDefault();
      // TODO: draft.discard
      would(route, 'discard the draft', { app });
      onDone();
    }}>
      <DrawerBody>
        <DrawerSection>
          <Text as="p" tone="secondary">Drops the draft's {changes} staged {changes === 1 ? 'change' : 'changes'}. Nothing published changes; staging again starts a new draft from latest.</Text>
        </DrawerSection>
      </DrawerBody>
      <DrawerFoot label="Discard actions">
        <Button type="submit" danger icon={Trash}>Discard the draft</Button>
        <Button variant="tertiary" onClick={onDone}>Keep it</Button>
      </DrawerFoot>
    </DrawerForm>
  );
}
