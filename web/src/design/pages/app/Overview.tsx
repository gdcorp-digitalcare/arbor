/*
 * An app's Overview (docs/2026-11-07-design-console-pages.md §3.7.1): Watch the app. Question: what is this app, what
 * is it made of, and how is it set up? It reads one view, the app's view/overview (docs/2026-11-08-design-console-views.md
 * §4; data/appViews.ts), from the current source. How it is running right now (what needs a person, the live sessions,
 * spend) is the Operations page's (Operations.tsx); the Overview carries only a bar that sums it up and links there.
 *
 *   intro band  a tinted surface across the content's width (the shell's padding taken back at its top and sides): the
 *               name large with its state as a steady dot and word (an app is named, so no id tag), Open a session at
 *               the row's right (the card's one verb, a light form in a drawer, ?peek=open), the fact line
 *               (AppFacts.tsx), then the summary the node serves (head.summary: the bundle's declared one, else the
 *               README's first sentence) in a larger face; a generic sentence where it has none.
 *   bar         OpsBar.tsx flush under the band: needs you, spend today with its hours, sessions, steps and errors,
 *               and the link to Operations. The whole bar is the link.
 *   left        the README (the capability sheet's About, rendered as Markdown with its headings under the page's, the
 *               sentence the band says cut from it), then Requirements, Configuration and Prompts, each a table whose
 *               rows keep their hairlines.
 *   right       parted from the left by one hairline, sections parted by space alone: Participants (a table of the
 *               roles and their access), Actors (a table: the name, the type in words with its mark, and what it is
 *               for), Sessions (the rules every session runs under, key and value, each key with a muted line saying
 *               what it is) and Recent deployments (ingress, revision, by, when, with a way to Deployments).
 *   help        a section's head may carry an info button that opens a reference drawer (console/Help.tsx, the topics
 *               in overviewHelp.ts; the open topic is in ?help=).
 *
 * An app nothing is published for says so where the columns would be; a sheet the node could not read draws none.
 *
 * Responsive (container `ov`, the page's root):
 *   1440  the band across the content; the two columns equal
 *   1024  as 1440, the columns narrower, tables keep their columns
 *   768   the two columns become one (the left, then the right, the hairline above it)
 *   390   as 768, the band's padding smaller, its name smaller; the bar shows needs you, spend and the link
 */
import { useState, type ReactNode } from 'react';
import {
  Button, Drawer, DrawerBody, DrawerFoot, DrawerForm, DrawerHead, DrawerSection, EntityRef, KindMark, kindWords, Label, Markdown, Segmented, Status, Text, Time, Title,
} from '../..';
import { actorKind } from '../../data/api/words';
import type { SheetRow, SheetSection } from '../../data/sheet';
import { Plus } from '../../icons';
import { useQueryState } from '../../console/query';
import { appOverviewLoaders } from '../../data/app';
import { useView } from '../../data/useView';
import type { AppOverviewView } from '../../data/appViews';
import { href, routes } from '../../console/paths';
import { ViewFailed, ViewLoading } from '../../console/ViewState';
import { HelpButton, HelpDrawer } from '../../console/Help';
import { FactLine, STATE } from './AppFacts';
import { actorLine, useAboutParts } from './aboutParts';
import { OpsBar } from './OpsBar';
import { OVERVIEW_HELP } from './overviewHelp';
import s from './Overview.module.css';

export function AppOverview({ name }: { name: string }) {
  const q = useView(['app.overview', name], appOverviewLoaders(name));
  if (q.isPending) return <ViewLoading what="the app" />;
  if (q.isError) return <ViewFailed what="The app's overview" error={q.error} source={q.source} />;
  return <AppOverviewBody view={q.data} />;
}

/** A verb's stand-in until it is wired: logs what it would call. */
function would(route: string, what: string, args: Record<string, unknown> = {}) {
  console.info(`[console] ${what} → ${route}`, args);
}

/** The query key of the Open a session drawer. */
export const PEEK = 'peek';

/** The intro where the node serves no summary for the app. */
export const INTRO = 'What this app is, what its sessions are doing now and what they cost today, and anything in it that is waiting on a person.';

export function AppOverviewBody({ view }: { view: AppOverviewView }) {
  const q = useQueryState();
  const opening = q.get(PEEK) === 'open';
  return (
    <div className={s.page}>
      <div className={s.top}>
        <Intro view={view} onOpen={() => q.set({ [PEEK]: 'open' })} />
        <OpsBar view={view} />
      </div>
      <Columns view={view} />
      <HelpDrawer topics={OVERVIEW_HELP} />
      <Drawer open={opening} onClose={() => q.close(PEEK)}>
        <DrawerHead kind="Session" title={`Open a session in ${view.head.name}`} />
        {opening && <OpenForm view={view} onDone={() => q.close(PEEK)} />}
      </Drawer>
    </div>
  );
}

/* The introduction. */

function Intro({ view, onOpen }: { view: AppOverviewView; onOpen: () => void }) {
  const h = view.head;
  const st = STATE[h.state];
  return (
    <section className={s.band} aria-label="Introduction">
      <div className={s.titleRow}>
        <span className={s.title}>
          <span className={s.name}><Title level="page">{h.name}</Title></span>
          <Status tone={st.tone}>{st.word}</Status>
        </span>
        <Button size="sm" icon={Plus} onClick={onOpen}>Open a session</Button>
      </div>
      <FactLine view={view} />
      <p className={s.summary}><Text size="lg">{h.summary ?? INTRO}</Text></p>
    </section>
  );
}

/* The two columns. */

function Columns({ view }: { view: AppOverviewView }) {
  const parts = useAboutParts(view);
  if (view.sheetUnread) return null;
  if (!parts) return <Text as="p" tone="tertiary">Nothing is published yet, so there is nothing to describe.</Text>;
  // what the app is set up with stays under the README (so a short README does not leave the column empty); who and what runs is the right column
  const SETUP = ['Needs', 'Configuration', 'Prompts'];
  const left = SETUP.flatMap((t) => parts.under.filter((x) => x.title === t));
  const side = parts.under.filter((x) => !SETUP.includes(x.title));
  return (
    <div className={s.cols}>
      <div className={s.left}>
        {parts.rest && <div className={s.prose}><Markdown source={parts.rest} from={3} /></div>}
        {left.map((sec) => <Part key={sec.title} section={sec} />)}
      </div>
      <div className={s.facts}>
        {parts.people && <Part section={parts.people} />}
        {parts.actors.length > 0 && <ActorTable rows={parts.actors} described={parts.described} />}
        {side.map((sec) => <Part key={sec.title} section={sec} />)}
        <DeployTable view={view} />
      </div>
    </div>
  );
}

/*
 * The sections of the right column and the setup under the README. A list is a table; a fixed set of keys is key and value with a muted line saying what the
 * key is. Sections are parted by space, never a rule; a table's rows keep their hairlines.
 */

/** How each section of the sheet reads: its plain title, and its table's column heads or, for known keys, their meaning. */
const PART: Record<string, { title: string; cols?: [string, string]; keys?: Record<string, string> }> = {
  People: { title: 'Participants', cols: ['Participant', 'Access'] },
  'A session': {
    title: 'Sessions',
    keys: {
      partition: 'How the app divides its sessions, for example a set per tenant.',
      budget: 'The most one session may spend before it parks.',
    },
  },
  Prompts: { title: 'Prompts', cols: ['Prompt', 'Source'] },
  Needs: { title: 'Requirements', cols: ['Requirement', 'Provided by'] },
  Configuration: { title: 'Configuration', cols: ['Setting', 'Value'] },
};

function PartHead({ id, title, count, aside, help }: { id: string; title: string; count?: number; aside?: ReactNode; help?: string }) {
  return (
    <div className={s.partHead}>
      <span className={s.partName}>
        <h3 id={id} className={s.partTitle}>{title}{count !== undefined && <> <span className={s.count}>{count}</span></>}</h3>
        {help && OVERVIEW_HELP[help] && <HelpButton topic={help} title={title} />}
      </span>
      {aside}
    </div>
  );
}

function Part({ section }: { section: SheetSection }) {
  const how = PART[section.title] ?? { title: section.title, cols: ['Name', 'Value'] as [string, string] };
  const id = `ov-part-${how.title.toLowerCase().replace(/[^a-z0-9]+/g, '-')}`;
  return (
    <div className={s.part} role="group" aria-labelledby={id}>
      <PartHead id={id} title={how.title} help={how.title.toLowerCase()} />
      {section.prose && <div className={s.prose}><Markdown source={section.prose} from={4} /></div>}
      {section.rows.length > 0 && (how.keys ? (
        <dl className={s.kv}>
          {section.rows.map((r) => (
            <div key={r.label} className={s.kvRow}>
              <dt><Text size="sm" weight="medium"><Markdown source={r.label} inline /></Text></dt>
              <dd className={s.stack}>
                <Text size="sm"><Markdown source={r.text} inline /></Text>
                {how.keys![r.label] && <Text size="xs" tone="tertiary">{how.keys![r.label]}</Text>}
              </dd>
            </div>
          ))}
        </dl>
      ) : (
        <table className={s.table}>
          <thead><tr><th scope="col"><Label>{how.cols![0]}</Label></th><th scope="col"><Label>{how.cols![1]}</Label></th></tr></thead>
          <tbody>
            {section.rows.map((r) => (
              <tr key={r.label}>
                <th scope="row" className={s.key}><Text size="sm" weight="medium"><Markdown source={r.label} inline /></Text></th>
                <td>
                  <Text size="sm" tone="secondary"><Markdown source={r.text} inline /></Text>
                  {r.ok === false && <> <Text size="xs" tone="warn" weight="medium">not met</Text></>}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      ))}
    </div>
  );
}

function ActorTable({ rows, described }: { rows: SheetRow[]; described: Map<string, string> }) {
  return (
    <div className={s.part} role="group" aria-labelledby="ov-part-actors">
      <PartHead id="ov-part-actors" title="Actors" count={rows.length} help="actors" />
      <table className={s.table}>
        <thead><tr><th scope="col"><Label>Actor</Label></th><th scope="col"><Label>Type</Label></th><th scope="col"><Label>Role</Label></th></tr></thead>
        <tbody>
          {rows.map((r) => {
            const kind = actorKind(r.cells.find((x) => x.key === 'kind')?.value ?? 'agent');
            const instanced = r.cells.some((x) => x.key === 'instance' && x.value === 'key');
            const description = described.get(r.label) ?? r.cells.find((x) => x.key === 'description')?.value;
            return (
              <tr key={r.label}>
                <th scope="row" className={s.key}><Text size="sm" weight="medium" mono>{r.label}</Text></th>
                <td className={s.key}><span className={s.kind}><KindMark kind={kind} instanced={instanced} /><Text size="sm" tone="secondary">{kindWords(kind, instanced)}</Text></span></td>
                <td>
                  <span className={s.stack}>
                    {description && <Text size="sm">{description}</Text>}
                    <Text size="xs" tone="tertiary">{actorLine(r)}</Text>
                  </span>
                </td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}

function DeployTable({ view }: { view: AppOverviewView }) {
  const app = view.head.name;
  return (
    <div className={s.part} role="group" aria-labelledby="ov-part-deployments">
      <PartHead id="ov-part-deployments" title="Recent deployments" help="deployments" aside={<a className={s.link} href={href(routes.appPage(app, 'deployments'))}>Deployments</a>} />
      {view.deployments.length === 0 ? <Text size="sm" tone="tertiary">nothing deployed yet</Text> : (
        <table className={s.table}>
          <thead><tr><th scope="col"><Label>Ingress</Label></th><th scope="col"><Label>Revision</Label></th><th scope="col"><Label>By</Label></th><th scope="col" className={s.end}><Label>When</Label></th></tr></thead>
          <tbody>
            {view.deployments.map((d) => (
              <tr key={`${d.ingress}:${d.at}`}>
                <th scope="row" className={s.key}><Text size="sm" weight="medium"><EntityRef kind="ingress" app={app} id={d.ingress} weight="medium" /></Text></th>
                <td><Text size="sm"><EntityRef kind="revision" app={app} id={d.revision} /></Text></td>
                <td><Text size="sm" tone="secondary">{d.by ?? '—'}</Text></td>
                <td className={s.end}><Time form="relative" at={d.at} now={view.asOf} size="sm" /></td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </div>
  );
}

/* Open a session: the page's one verb, a light form (an ingress and a root). */

export function OpenForm({ view, onDone }: { view: AppOverviewView; onDone: () => void }) {
  const [ingress, setIngress] = useState(view.head.live?.ingress ?? view.ingresses[0]?.name ?? '');
  const [root, setRoot] = useState(view.roots[0] ?? '');
  const target = view.ingresses.find((i) => i.name === ingress);
  return (
    <DrawerForm label="Open a session" onSubmit={(e) => {
      e.preventDefault();
      // TODO: sessions.open (through @arbor/client), the root named where the route says gateway
      would('sessions.open', 'open a session', { app: view.head.name, ingress, root });
      onDone();
    }}>
      <DrawerBody>
        {/* a choice of a few, so a Segmented under a label, not a Field (a label around buttons would click the first) */}
        <DrawerSection title="Ingress">
          <span className={s.choice}>
            <Segmented label="Ingress" value={ingress} onChange={setIngress} options={view.ingresses.map((i) => ({ value: i.name, label: i.name }))} />
            {target && <Text size="xs" tone="tertiary">{target.kind} · {target.public ? 'public' : 'private'} · → {target.target}</Text>}
          </span>
        </DrawerSection>
        <DrawerSection title="Root">
          <span className={s.choice}>
            <Segmented label="Root" value={root} onChange={setRoot} options={view.roots.map((r) => ({ value: r, label: r }))} />
          </span>
        </DrawerSection>
      </DrawerBody>
      <DrawerFoot label="Open actions"><Button type="submit" variant="primary" disabled={!root}>Open session</Button></DrawerFoot>
    </DrawerForm>
  );
}
