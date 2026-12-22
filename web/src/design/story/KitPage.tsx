import { useState, type ReactNode } from 'react';
import {
  ActionBar, ActorName, Avatar, Button, Card, CardGrid, Bytes, Core, Count, Drawer, DrawerBody, DrawerDocument, DrawerFact, DrawerFacts, DrawerFigures, DrawerFoot, DrawerHead, DrawerList, DrawerSection, DrawerTabs, Duration, EntityRef, Field, JsonInput, Figure, IconButton, Id, IdTag, Label, Tooltip, TreeBranch, Money, Num, Panel, Participant, Ref, Ring, RingsGround, Row, Segmented, Stack,
  Status, Switch, Tag, Text, TextInput, Time, Title, Tokens,
  KindMark, kindWords, type ActorKind, type StatusTone, type TagTone,
} from '..';
import { Archive, Copy, Dots, GitFork, LayoutGrid, Plus, Refresh, Search, Send, Stop, Trash, X } from '../icons';
import { useQueryState } from '../console/query';
import { cn } from '../cn';
import { TerminalSpecimen } from './specimens/Terminal';
import { WorkbenchSpecimen } from './specimens/Workbench';
import { DrillDownShell } from './shells/DrillDown';
import { RailShell } from './shells/Rail';
import { TreeShell } from './shells/Tree';
import { HybridShell } from './shells/Hybrid';
import { SessionTabs } from './pages/SessionTabs';
import { SessionSplit } from './pages/SessionSplit';
import { SessionColumn } from './pages/SessionColumn';
import { MarkStories } from './Marks';
import { Stand } from '../figure/Stand';
import { Tank } from '../figure/Tank';
import { CoreSample } from '../figure/CoreSample';
import { Bench } from '../figure/Bench';
import type { CoreStep } from '../figure/coreSampleFigure';
import type { Level } from './shells/fixture';
import s from './story.module.css';

type Scheme = 'day' | 'night';

/** The ground's treatment: a texture on the page's ground, or none. */
const GROUND_OPTIONS = [
  { value: 'rings', label: 'Rings' },
  { value: 'none', label: 'Plain' },
];
const SCHEME_OPTIONS = [
  { value: 'day', label: 'Day' },
  { value: 'night', label: 'Night' },
];

const LEVELS: Level[] = ['environment', 'app', 'session'];
/** The session page's variants, each a story under story/pages, each inside the chosen shell. */
const PAGES: [string, string, () => ReactNode][] = [
  ['Tabs', 'the Workbench centre as it stands: one view at a time under a tab row, the inspector beside', SessionTabs],
  ['Split', 'no tabs: the ledger with its core above, the conversation beside it, the actors as cores', SessionSplit],
  ['Column', 'one reading column: the core as its spine, actors and conversation folded into the flow', SessionColumn],
];
/** The three shell variants, each a story under story/shells. */
const SHELLS: [string, string, (p: { level: Level }) => ReactNode][] = [
  ['Bar and rail', 'the drill-down bar and breadcrumb for moving between contexts, the rail for moving within one', HybridShell],
  ['Drill-down', 'one bar for the current level, a breadcrumb spine with switchers above it', DrillDownShell],
  ['Collapsing rail', 'the parent level stays as an icon rail; the current level expands beside it', RailShell],
  ['Tree', 'the whole hierarchy as one tree, the current branch open', TreeShell],
];

const SECTIONS = [
  ['session', 'Session'], ['shell', 'Shell'],
  ['layouts', 'Layouts'], ['colour', 'Colour'], ['type', 'Type'], ['values', 'Values'], ['marks', 'Marks'], ['space', 'Space'], ['actions', 'Button'],
  ['status', 'Status'], ['fields', 'Fields'], ['panels', 'Panel'], ['drawer', 'Drawer'], ['next', 'Next'],
] as const;

/**
 * The design system's story page (`/kit`): the kit's two layouts on a slice of
 * the session page, then every atom of src/design in each of its states, in the
 * theme (theme.css). It renders outside the console's shell and needs no node.
 * The scheme lives in the query string (`?scheme=day|night`, day by default),
 * so a view can be linked to; the page sets it as data-scheme on its own root,
 * and the ground's treatment the same way (`?ground=rings|none`, data-ground).
 * The root carries the ground (.ground): the texture is on the page only, and
 * every story with text sits on plain paper over it.
 *
 * Its tiers: primary, the two layouts; secondary, the atoms' stories;
 * tertiary, token names and the plan.
 */
export default function KitPage() {
  const q = useQueryState();
  const scheme: Scheme = q.get('scheme') === 'night' ? 'night' : 'day';
  const ground = q.get('ground') === 'none' ? 'none' : 'rings';
  return (
    <div data-scheme={scheme === 'night' ? 'dark' : 'light'} data-ground={ground} className={cn(s.page, 'ground')}>
      <header className={s.toolbar}>
        <Row gap="3" align="baseline">
          <span className={s.brand}>Arbor</span>
          <Label>Kit</Label>
        </Row>
        <Row gap="3" wrap>
          <Segmented size="sm" label="Scheme" options={SCHEME_OPTIONS} value={scheme} onChange={(v) => q.set({ scheme: v === 'day' ? null : v }, { replace: true })} />
          <Segmented size="sm" label="Ground" options={GROUND_OPTIONS} value={ground} onChange={(v) => q.set({ ground: v === 'rings' ? null : v }, { replace: true })} />
          <nav aria-label="Sections" className={s.anchors}>
            {SECTIONS.map(([id, name]) => <a key={id} href={`#${id}`} className={s.anchor}>{name}</a>)}
          </nav>
        </Row>
      </header>

      <main className={s.content}>
        <Section id="session" title="The session page, three ways" role="The first page, the arborist's day: one session in the chosen shell, with the inspector, the values, the core as the ledger's scrubber and the open ring for spend. The variants disagree on one thing: how the actors, the ledger and the conversation share the centre.">
          <Stack gap="10">
            {PAGES.map(([name, hint, Page]) => (
              <div key={name} className={s.frame}>
                <Stack gap="6">
                  <Row gap="3" align="baseline" wrap><Title level="section">{name}</Title><Text tone="secondary">{hint}</Text></Row>
                  <div className={s.shellFrame}><Page /></div>
                </Stack>
              </div>
            ))}
          </Stack>
        </Section>

        <Section id="shell" title="The shell, three ways" role="How the operator moves through the hierarchy (environment, app, session): each variant shown at all three levels with the same body inside. A level shows its own nav and three vitals and one line of its parent's, never the parent's nav; the breadcrumb is the way up; one palette from everywhere.">
          <Stack gap="10">
            {SHELLS.map(([name, hint, Shell]) => (
              <div key={name} className={s.frame}>
                <Stack gap="6">
                  <Row gap="3" align="baseline" wrap><Title level="section">{name}</Title><Text tone="secondary">{hint}</Text></Row>
                  {LEVELS.map((level) => (
                    <Stack key={level} gap="2">
                      <Label>{level}</Label>
                      <div className={s.shellFrame}><Shell level={level} /></div>
                    </Stack>
                  ))}
                  {Shell === HybridShell && (
                    <>
                      <Stack gap="2">
                        <Label>session, the rail collapsed (its vitals in the bar)</Label>
                        <div className={s.shellFrame}><HybridShell level="session" palette={false} collapsed stateKey="kit.session.collapsed" /></div>
                      </Stack>
                      <Stack gap="2">
                        <Label>session at 390 (the drawer's toggle, the breadcrumb cut to its last segment)</Label>
                        <div className={cn(s.shellFrame, s.shellFrameNarrow)}><HybridShell level="session" palette={false} stateKey="kit.session.narrow" /></div>
                      </Stack>
                    </>
                  )}
                </Stack>
              </div>
            ))}
          </Stack>
        </Section>

        <Section id="layouts" title="Layouts" role="A layout is a page object's structure, density and navigation, chosen per job (layouts.css, data-layout on its root); the theme is the same on both.">
          <Stack gap="12">
            <Layout title="Workbench" job="Centres shipping revisions and inspecting the tree: a navigator, the selected thing, an inspector.">
              <WorkbenchSpecimen />
            </Layout>
            <Layout title="Terminal" job="Centres watching a session live from the keyboard: a status bar, a packed grid, a log tail, a command line.">
              <TerminalSpecimen />
            </Layout>
          </Stack>
        </Section>

        <Section id="colour" title="Colour roles" role="Every role the theme defines, in the selected scheme. A component names a role, never a colour.">
          <ColourRoles />
        </Section>

        <Section id="type" title="Type" role="Nine sizes, two weights and a third for emphasis, three inks. Emphasise with weight and ink before size.">
          <TypeStories />
        </Section>

        <Section id="values" title="Values" role="One fact each, the same way everywhere: its face, its precision, its unit, its cut, and its full form in the title. A value has no colour of its own; numbers align to the end.">
          <ValueStories />
        </Section>

        <Section id="marks" title="Marks" role="A mark is a drawing of data (Ring and Core, in Values) or an icon that is obvious at first sight: the tool, not the tree; an established symbol before one of ours. Each kept mark in the row it sits in, beside the row as it was.">
          <Stack gap="10">
            <MarkStories />
            <Story caption="TreeBranch: a tree drawn a row at a time, three levels; the verticals meet, an ancestor's runs on while a later sibling follows">
              <div className={s.treeStory}>
                {TREE.map(([name, ancestors, last, depth]) => (
                  <div key={name} className={s.treeRow}>
                    {depth > 0 && <TreeBranch ancestors={ancestors} last={last} />}
                    <KindMark kind="agent" />
                    <Text>{name}</Text>
                  </div>
                ))}
              </div>
            </Story>
            <Story caption="Tooltip: on hover after a short rest (at once while moving along a row), on focus at once; above the trigger, below where the top has no room">
              <Row gap="6" wrap align="center">
                <Tooltip label="Fork the session"><Button icon={GitFork}>Fork</Button></Tooltip>
                <IconButton icon={Copy} label="Copy id" />
                <IdTag id="0ee431f0-8d2a-4c1e-9b7f-3a6c5d2e1f00" size="md" />
                <KindMark kind="agent" instanced />
              </Row>
            </Story>
            {(['asterisk', 'tray', 'dots'] as const).map((treatment) => (
              <Story key={treatment} caption={`KindMark: an actor's kind, each kind plain and instanced; instanced as ${TREATMENT_WORDS[treatment]}`}>
                <Row gap="6" wrap align="center">
                  {KINDS.flatMap((kind) => [false, true].map((instanced) => (
                    <Row key={`${kind}-${instanced}`} gap="2" align="center">
                      <KindMark kind={kind} instanced={instanced} treatment={treatment} />
                      <Text size="sm">{kindWords(kind, instanced)}</Text>
                    </Row>
                  )))}
                </Row>
              </Story>
            ))}
          </Stack>
        </Section>

        <Section id="space" title="Space, corners and depth" role="The space scale, packed at the bottom and spread at the top; the theme's two radii; three shadows, chosen by how far a thing sits off the page.">
          <SpaceStories />
        </Section>

        <Section id="actions" title="Button" role="Named by tier: one primary per page, chosen by likelihood; a destructive action is tertiary until its confirmation.">
          <ButtonStories />
        </Section>

        <Section id="status" title="Status, Tag and Count" role="A state is a dot and a word, a tag is metadata; colour never carries the meaning alone. Running is drawn in the ink, its pulse the signal.">
          <StatusStories />
        </Section>

        <Section id="fields" title="Fields" role="A label above its control, a hint or an error below; every control shares the button's heights.">
          <FieldStories />
        </Section>

        <Section id="panels" title="Panel" role="A block that groups related content; reach for space first and a surface second.">
          <Stack gap="10">
            <PanelStories />
            <CardGridStories />
            <RingsStories />
          </Stack>
        </Section>

        <Section id="drawer" title="Drawer" role="A child peeked from its parent, in one layout: the head (kind, title, id tag, state, Open page), tabs, the body's sections, the verbs in the foot.">
          <DrawerStories />
        </Section>

        <Section id="next" title="What comes next" role="The planned stack, bottom up. Built components are marked; the rest come later.">
          <NextStories />
        </Section>
      </main>
    </div>
  );
}

/** One layout in a frame of plain paper: its name and the job it centres on one line, then the layout, full-bleed to the frame's edges. */
function Layout({ title, job, children }: { title: string; job: string; children: ReactNode }) {
  return (
    <div className={s.frame}>
      <Stack gap="10">
        <Row gap="3" align="baseline" wrap>
          <Title level="section">{title}</Title>
          <Text tone="secondary">{job}</Text>
        </Row>
        {children}
      </Stack>
    </div>
  );
}

/** A section of the story page: its title, the one sentence that says what its components are for, and its stories. */
function Section({ id, title, role, children }: { id: string; title: string; role: string; children: ReactNode }) {
  return (
    <section id={id} className={s.section}>
      <Stack gap="8">
        <Stack gap="2">
          <Title level="section">{title}</Title>
          <p className={s.role}>{role}</p>
        </Stack>
        {children}
      </Stack>
    </section>
  );
}

/** One story: a caption above what it shows. */
function Story({ caption, children }: { caption: string; children: ReactNode }) {
  return (
    <Stack gap="3">
      <Label>{caption}</Label>
      <div>{children}</div>
    </Stack>
  );
}

function Swatch({ role, className, children }: { role: string; className: string | undefined; children?: ReactNode }) {
  return (
    <div className={s.swatch}>
      <div className={cn(s.chip, className)}>{children}</div>
      <Text mono size="xs" tone="tertiary">{role}</Text>
    </div>
  );
}

function ColourRoles() {
  return (
    <Stack gap="8">
      <Story caption="Paper">
        <Row gap="4" wrap align="start">
          {['paper', 'paper-soft', 'paper-deep', 'paper-float'].map((r) => <Swatch key={r} role={r} className={s[`sw-${r}`]} />)}
        </Row>
      </Story>
      <Story caption="Ink">
        <Row gap="4" wrap align="start">
          {['ink', 'ink-soft', 'ink-mute'].map((r) => (
            <div key={r} className={s.swatch}>
              <div className={cn(s.chip, s['sw-paper'], s[`tx-${r}`])}>Aa</div>
              <Row gap="15"><span className={cn(s.dot, s[`sw-${r}`])} /><Text mono size="xs" tone="tertiary">{r}</Text></Row>
            </div>
          ))}
        </Row>
      </Story>
      <Story caption="Line">
        <Row gap="4" wrap align="start">
          {['rule', 'rule-strong'].map((r) => <Swatch key={r} role={r} className={s[`sw-${r}`]} />)}
        </Row>
      </Story>
      <Story caption="Accent">
        <Row gap="4" wrap align="start">
          {['accent', 'accent-hover', 'accent-soft'].map((r) => <Swatch key={r} role={r} className={s[`sw-${r}`]} />)}
          <Swatch role="accent-ink" className={cn(s['sw-paper'], s['tx-accent-ink'])}>Aa</Swatch>
          <Swatch role="on-accent" className={cn(s['sw-accent'], s['tx-on-accent'])}>Aa</Swatch>
        </Row>
      </Story>
      <Story caption="States">
        <Row gap="4" wrap align="start">
          {['live', 'ok', 'warn', 'bad'].map((r) => <Swatch key={r} role={`${r}-ink on ${r}-soft`} className={cn(s[`sw-${r}-soft`], s[`tx-${r}-ink`])}>Aa</Swatch>)}
        </Row>
      </Story>
      <Story caption="Lanes">
        <Row gap="5" wrap>
          {[1, 2, 3, 4, 5, 6, 7, 8].map((n) => (
            <Row key={n} gap="15">
              <span className={cn(s.dot, s[`sw-lane-${n}`])} />
              <Text mono size="xs" tone="tertiary">{n}</Text>
            </Row>
          ))}
        </Row>
      </Story>
    </Stack>
  );
}

/** The type scale as tokens.css defines it, for display: [step, size px, line height px]. */
const TYPE_SCALE = [
  ['2xs', 11, 16], ['xs', 12, 16], ['sm', 13, 20], ['base', 15, 24], ['md', 17, 24], ['lg', 20, 28], ['xl', 24, 32], ['2xl', 32, 36], ['3xl', 44, 48],
] as const;

function TypeStories() {
  return (
    <Stack gap="10">
      <Story caption="Sizes">
        <Stack gap="3">
          {TYPE_SCALE.map(([step, px, lh]) => (
            <div key={step} className={s['type-row']}>
              <Text mono size="xs" tone="tertiary">--text-{step}</Text>
              <Text mono size="xs" tone="tertiary">{px} / {lh}</Text>
              <Text size={step}>Sessions run as trees of actors</Text>
            </div>
          ))}
        </Stack>
      </Story>
      <Story caption="Three tiers in a list row">
        <Row gap="3" align="baseline" wrap>
          <Text weight="medium">support-main</Text>
          <Text tone="secondary">5 actors · r2 · front</Text>
          <Text size="xs" tone="tertiary" mono>16:03:20</Text>
        </Row>
      </Story>
      <Row gap="10" wrap align="start">
        <Story caption="Label"><Label>By actor</Label></Story>
        <Story caption="Title page"><Title level="page">support-main</Title></Story>
        <Story caption="Title section"><Title level="section">Configuration</Title></Story>
      </Row>
      <Row gap="10" wrap align="start">
        <Story caption="Figure md"><Figure label="Steps" value="36" sub="no cap" /></Story>
        <Story caption="Figure lg"><Figure size="lg" label="Spent" value="$0.0023" sub="of $0.1000 budget" /></Story>
      </Row>
      <Story caption="Digits: mono, then the sans with tabular numerals">
        <Stack gap="1">
          <Text mono>0ee431f0  $0.0023  16:04:17.389</Text>
          <Text tnum>0ee431f0  $0.0023  16:04:17.389</Text>
        </Stack>
      </Story>
    </Stack>
  );
}

/** The reader's now for the stories, fixed so the relative forms do not drift: Nov 7, 16:06:20 local. */
const NOW = new Date(2026, 10, 7, 16, 6, 20);
const at = (h: number, m: number, sec: number, ms = 0, day = 7) => new Date(2026, 10, day, h, m, sec, ms);

/** One specimen of a value: what it is given, in the mono, then what it renders. */
function Spec({ given, children }: { given: string; children: ReactNode }) {
  return (
    <div className={s.specimen}>
      <dt><Text mono size="xs" tone="tertiary">{given}</Text></dt>
      <dd>{children}</dd>
    </div>
  );
}

/** Sessions' costs per step for the Ring and Core stories (micro-dollars, oldest first), made by rule so they never drift. */
const COSTS = {
  /** 36 steps at much the same cost. */
  even: Array.from({ length: 36 }, (_, i) => 60 + ((i * 7) % 5)),
  /** 12 steps, the cost front-loaded: a long first prompt, then cheap follow-ups. */
  front: Array.from({ length: 12 }, (_, i) => Math.round(900 * 0.72 ** i)),
  /** 12 cheap steps and one huge one (the seventh). */
  huge: Array.from({ length: 12 }, (_, i) => (i === 6 ? 4000 : 40 + ((i * 13) % 20))),
  /** 36 steps, uneven: runs of cheap tool calls between expensive model turns. */
  uneven: Array.from({ length: 36 }, (_, i) => (i % 6 === 0 ? 220 + ((i * 31) % 90) : 15 + ((i * 17) % 40))),
  /** 300 steps: an expensive start, a quiet middle, a burst near the end. */
  long: Array.from({ length: 300 }, (_, i) => (i < 30 ? 400 - i * 10 : i > 240 && i < 270 ? 300 : 20 + ((i * 29) % 30))),
};
const total = (costs: number[]) => costs.reduce((a, b) => a + b, 0);
/** A three-level tree for the TreeBranch story: [name, ancestors' continuations, last of its siblings, depth]. */
const TREE: [string, boolean[], boolean, number][] = [
  ['front', [], false, 0],
  ['triage', [], false, 1],
  ['classify', [true], false, 2],
  ['route', [true], true, 2],
  ['lookup-order', [], false, 1],
  ['draft-reply', [], true, 1],
  ['tone-check', [false], true, 2],
];
/** The KindMark story's instanced treatments, in words. */
const TREATMENT_WORDS = {
  tray: 'the tray (two rules under it, sheets seen edge on)',
  dots: 'the dots (three under it)',
  asterisk: 'the asterisk (the default: three crossing hairlines under it)',
} as const;
/** The four kinds of actor, for the KindMark story. */
const KINDS: ActorKind[] = ['actor', 'agent', 'relay', 'a2a'];
/** The Stand's story: three seeds side by side, so the owner sees how stands differ between sessions. */
const STAND_SEEDS = [7, 1234, 98765];
/** The Tank's story: a dollar's budget (in micro-dollars) and three spends against it: well under, near the line, over it. */
const TANK_CAP = 1_000_000;
const TANK_SHARES = [0.35, 0.95, 1.06];
/** A made-up ledger for the CoreSample's story: n steps of a few hundred micro-dollars each, held and crashed where asked. */
const coreLedger = (n: number, held: number[] = [], crashed: number[] = []): CoreStep[] =>
  Array.from({ length: n }, (_, i) => ({ cost: 140 + ((i * 131) % 420), held: held.includes(i), crashed: crashed.includes(i) }));
/** The CoreSample's story: a short ledger, one with two held calls and a crash in view, a long one past its hundredth step. */
const CORE_LEDGERS = [
  { name: '12 steps', steps: coreLedger(12) },
  { name: '60 steps, two held, one crashed', steps: coreLedger(60, [51, 56], [53]) },
  { name: '140 steps', steps: coreLedger(140) },
];
/** The Bench's story: an actor idle with replies taken, one busy on a step, one backed up. */
const BENCH_STATES = [
  { name: 'idle', waiting: 0, working: false, sent: 4, step: 11 },
  { name: 'busy', waiting: 3, working: true, sent: 5, step: 24 },
  { name: 'backed up', waiting: 8, working: true, sent: 6, step: 57 },
];
/** The marks of the Core stories: a held call, a failure and the current step. */
const MARKS = [{ at: 20, tone: 'warn' }, { at: 32, tone: 'bad' }, { at: 36, tone: 'accent' }] as const;

function ValueStory({ caption, children }: { caption: string; children: ReactNode }) {
  return <Story caption={caption}><dl className={s.specimens}>{children}</dl></Story>;
}

function ValueStories() {
  return (
    <Stack gap="10">
      <div className={s.values}>
        <ValueStory caption="Id">
          <Spec given="0ee431f0-8d2a-4c1e-…"><Id id="0ee431f0-8d2a-4c1e-9b7f-3a6c5d2e1f00" /></Spec>
          <Spec given="full"><Id id="0ee431f0-8d2a-4c1e" full /></Spec>
          <Spec given="tone primary"><Id id="b7c45e4d-1f" tone="primary" /></Spec>
          <Spec given="shorter than 8: 91c0"><Id id="91c0" /></Spec>
          <Spec given="none"><Id id={undefined} /></Spec>
        </ValueStory>

        <ValueStory caption="IdTag: the id nailed to its thing; a click copies the whole id (the glyph a check a moment)">
          <Spec given="md, copy"><IdTag id="0ee431f0-8d2a-4c1e-9b7f-3a6c5d2e1f00" size="md" /></Spec>
          <Spec given="sm, copy"><IdTag id="b7c45e4d-0a1e-4b8c-9d21-6f3e8a7c1b05" /></Spec>
          <Spec given="copy false"><IdTag id="91c0aa17-5d6e-4f70-8a9b-c0d1e2f3a455" copy={false} /></Spec>
          <Spec given="stamp false, beside a title that shows the id"><IdTag id="8bb0d402-0a1e-4b8c-9d21-6f3e8a7c1b05" size="md" stamp={false} /></Spec>
        </ValueStory>

        <ValueStory caption="Ref">
          <Spec given="r2"><Ref>r2</Ref></Spec>
          <Spec given="kind code"><Ref kind="code">0.1.0-dev.1</Ref></Spec>
          <Spec given="sha256:9f2c1e07a1b2…"><Ref kind="build">sha256:9f2c1e07a1b2c3d4e5f60718293a4b5c</Ref></Spec>
          <Spec given="latest, secondary"><Ref tone="secondary">latest</Ref></Spec>
          <Spec given="emphasis medium"><Ref emphasis="medium">r12</Ref></Spec>
        </ValueStory>

        <ValueStory caption="EntityRef: a ref to an Arbor entity is a link to it, in the sentence's face (peek opens the page's drawer instead)">
          <Spec given="app"><Text size="sm">Opened in <EntityRef kind="app" app="support" />.</Text></Spec>
          <Spec given="revision, medium"><Text size="sm" weight="medium">pinned <EntityRef kind="revision" app="support" id="r2" weight="medium" /></Text></Spec>
          <Spec given="release"><Text size="sm">from release <EntityRef kind="release" app="support" id="0.1.0-dev.1" /></Text></Spec>
          <Spec given="ingress"><Text size="sm">through <EntityRef kind="ingress" app="support" id="latest" /> → r2</Text></Spec>
          <Spec given="placement"><Text size="sm">placed on <EntityRef kind="placement" id="eu-1" /></Text></Spec>
          <Spec given="actor"><Text size="sm">woken by <EntityRef kind="actor" app="support" session="0ee431f0" id="front" /></Text></Spec>
          <Spec given="session"><Text size="sm">forked from <EntityRef kind="session" app="support" session="0ee431f0">session 0ee431f0</EntityRef></Text></Spec>
          <Spec given="node"><Text size="sm">claimed by <EntityRef kind="node" id="node-a" /></Text></Spec>
          <Spec given="partition"><Text size="sm">in partition <EntityRef kind="partition" app="support" id="acme" /></Text></Spec>
        </ValueStory>

        <ValueStory caption="Time (now 16:06:20)">
          <Spec given="clock"><Time at={at(16, 3, 20)} /></Spec>
          <Spec given="precise"><Time form="precise" at={at(16, 4, 17, 389)} /></Spec>
          <Spec given="across midnight (now 00:00:30)"><Time form="precise" at={at(23, 59, 58, 120, 6)} now={at(0, 0, 30)} /></Spec>
          <Spec given="relative, 12s back"><Time form="relative" at={at(16, 6, 8)} now={NOW} /></Spec>
          <Spec given="relative, 2m back"><Time form="relative" at={at(16, 4, 20)} now={NOW} /></Spec>
          <Spec given="relative, 5h ahead"><Time form="relative" at={at(21, 6, 20)} now={NOW} /></Spec>
          <Spec given="relative, 3d back"><Time form="relative" at={at(16, 6, 20, 0, 4)} now={NOW} /></Spec>
          <Spec given="not an instant"><Time at="soon" /></Spec>
        </ValueStory>

        <ValueStory caption="Duration">
          <Spec given="830"><Duration ms={830} /></Spec>
          <Spec given="4250"><Duration ms={4250} /></Spec>
          <Spec given="85000"><Duration ms={85_000} /></Spec>
          <Spec given="2h 4m"><Duration ms={2 * 3600_000 + 4 * 60_000} /></Spec>
          <Spec given="3 days"><Duration ms={3 * 86400_000} /></Spec>
          <Spec given="-500, refused"><Duration ms={-500} /></Spec>
        </ValueStory>

        <ValueStory caption="Money">
          <Spec given="0"><Money micros={0} /></Spec>
          <Spec given="2300"><Money micros={2300} /></Spec>
          <Spec given="12340000"><Money micros={12_340_000} /></Spec>
          <Spec given="cap 100000"><Money micros={2300} cap={100_000} /></Spec>
          <Spec given="emphasis, xl, cap"><Money micros={2300} cap={100_000} emphasis size="xl" /></Spec>
        </ValueStory>

        <ValueStory caption="Tokens">
          <Spec given="0"><Tokens count={0} /></Spec>
          <Spec given="993"><Tokens count={993} /></Spec>
          <Spec given="1800"><Tokens count={1800} /></Spec>
          <Spec given="1200000"><Tokens count={1_200_000} /></Spec>
          <Spec given="3400000000"><Tokens count={3_400_000_000} /></Spec>
          <Spec given="in 12000, out 1800"><Tokens inOut={[12_000, 1800]} /></Spec>
          <Spec given="in 0, out 0, secondary"><Tokens inOut={[0, 0]} tone="secondary" /></Spec>
        </ValueStory>

        <ValueStory caption="Bytes">
          <Spec given="0"><Bytes bytes={0} /></Spec>
          <Spec given="812"><Bytes bytes={812} /></Spec>
          <Spec given="1536"><Bytes bytes={1536} /></Spec>
          <Spec given="3565158"><Bytes bytes={3_565_158} /></Spec>
          <Spec given="2 GiB"><Bytes bytes={2 * 1024 ** 3} /></Spec>
        </ValueStory>

        <ValueStory caption="Num">
          <Spec given="0"><Num value={0} /></Spec>
          <Spec given="24"><Num value={24} /></Spec>
          <Spec given="36, unit steps"><Num value={36} unit="steps" /></Spec>
          <Spec given="12345, unit calls"><Num value={12_345} unit="calls" /></Spec>
          <Spec given="5, emphasis medium"><Num value={5} emphasis="medium" /></Spec>
        </ValueStory>

        <ValueStory caption="ActorName">
          <Spec given="lane 1"><ActorName name="front" lane={1} /></Spec>
          <Spec given="lane 2, emphasis"><ActorName name="triage" lane={2} emphasis /></Spec>
          <Spec given="no lane"><ActorName name="archivist" /></Spec>
          <Spec given="definition"><ActorName name="front" lane={1} definition="urn:arbor:support:r2:front-desk" /></Spec>
          <Spec given="lanes 1–8">
            <Row gap="3" wrap>
              {([1, 2, 3, 4, 5, 6, 7, 8] as const).map((n) => <ActorName key={n} name={String(n)} lane={n} />)}
            </Row>
          </Spec>
        </ValueStory>

        <ValueStory caption="Participant">
          <Spec given="player Ana"><Participant audience="player" subject="Ana" /></Spec>
          <Spec given="employee local"><Participant audience="employee" subject="local" /></Spec>
          <Spec given="you"><Participant audience="employee" subject="local" you /></Spec>
          <Spec given="no subject"><Participant audience="anonymous" /></Spec>
        </ValueStory>

        <ValueStory caption="Avatar: one neutral mark, the audience a word beside it">
          <Spec given="Ana"><Avatar subject="Ana" /></Spec>
          <Spec given="local"><Avatar subject="local" /></Spec>
          <Spec given="no subject"><Avatar /></Spec>
          <Spec given="presence active"><Avatar subject="Richard" presence="active" /></Spec>
          <Spec given="presence idle"><Avatar subject="Tim" presence="idle" /></Spec>
          <Spec given="in a row">
            <Row gap="2" align="center"><Avatar subject="Ana" /><Text weight="medium">Ana</Text><Text tone="tertiary">customer</Text></Row>
          </Spec>
        </ValueStory>

        <ValueStory caption="Ring, steps: sm, then md with a label">
          {[0, 1, 6, 24, 300].map((n) => (
            <Spec key={n} given={`steps ${n}`}>
              <Row gap="6">
                <Ring steps={n} />
                <Ring steps={n} size="md"><Num value={n} unit={n === 1 ? 'step' : 'steps'} /></Ring>
              </Row>
            </Spec>
          ))}
        </ValueStory>

        <ValueStory caption="Ring, costs: a ring as wide as its step's cost; md, then md seeded, then sm seeded">
          {([['even, 36', COSTS.even], ['front-loaded, 12', COSTS.front], ['one huge, 12', COSTS.huge], ['300, binned', COSTS.long]] as const).map(([given, costs], i) => (
            <Spec key={given} given={given}>
              <Row gap="6">
                <Ring costs={costs} size="md" />
                <Ring costs={costs} size="md" seed={`actor-${i}-7f3a`}><Money micros={total(costs)} /></Ring>
                <Ring costs={costs} seed={`actor-${i}-7f3a`} />
              </Row>
            </Spec>
          ))}
          <Spec given="seeds: four actors, the same costs">
            <Row gap="4">
              {['planner', 'researcher', 'writer', 'critic'].map((seed) => <Ring key={seed} costs={COSTS.uneven.slice(0, 9)} size="md" seed={seed} />)}
            </Row>
          </Spec>
        </ValueStory>

        <ValueStory caption="Ring, fraction: sm, then md with a label">
          {[0, 0.023, 0.5, 1].map((f) => (
            <Spec key={f} given={`fraction ${f}`}>
              <Row gap="6">
                <Ring fraction={f} />
                <Ring fraction={f} size="md"><Money micros={f * 100_000} cap={100_000} /></Ring>
              </Row>
            </Spec>
          ))}
        </ValueStory>

        <ValueStory caption="Ring, fraction at lg: the figure inside, its cap beneath">
          {[0, 0.023, 0.5, 1].map((f) => (
            <Spec key={f} given={`fraction ${f}`}>
              <Ring fraction={f} size="lg">
                <Money micros={f * 100_000} size="base" emphasis="medium" />
                <Money micros={100_000} size="xs" tone="tertiary" />
              </Ring>
            </Spec>
          ))}
        </ValueStory>

        <ValueStory caption="Core: a session's ledger as a core sample, a band a step, oldest at the left">
          <Spec given="sm, even, 36"><Core costs={COSTS.even}>36 steps · <Money micros={total(COSTS.even)} size="xs" tone="tertiary" /></Core></Spec>
          <Spec given="md, even, 36"><Core costs={COSTS.even} size="md" /></Spec>
          <Spec given="md, uneven, 36"><Core costs={COSTS.uneven} size="md" /></Spec>
          <Spec given="md, uneven, marks"><Core costs={COSTS.uneven} size="md" marks={MARKS}>36 steps · held at 20 · failed at 32</Core></Spec>
          <Spec given="md, 300, binned"><Core costs={COSTS.long} size="md">300 steps · <Money micros={total(COSTS.long)} size="xs" tone="tertiary" /></Core></Spec>
          <Spec given="sm, steps 300, no costs"><Core steps={300} /></Spec>
        </ValueStory>
      </div>

      <Story caption="Stand: a forest growing, a tree a step (24 to 72), placed and mixed by the session's id; three seeds at 48, at the head's height, as three sessions would differ">
        <div className={s.stands}>
          {STAND_SEEDS.map((seed) => (
            <figure key={seed} className={s.stand}>
              <div className={s.standHead}><Stand count={48} seed={seed} href="#values" label={`A stand of trees, seed ${seed}`} /></div>
              <figcaption><Text mono size="xs" tone="tertiary">seed {seed}</Text></figcaption>
            </figure>
          ))}
        </div>
      </Story>

      <Story caption="Tank: spend as water in a clear tank, the dashed line the budget; a faucet drips and each drop lands as a ripple; past the cap the water runs over the plinth. Three spends of a dollar, at lg, by day and by night">
        <div className={s.stands}>
          {(['light', 'dark'] as const).flatMap((scheme) => TANK_SHARES.map((share) => (
            <figure key={`${scheme}-${share}`} className={s.stand}>
              <div className={s.tankFrame} data-scheme={scheme}>
                <Tank spent={share * TANK_CAP} cap={TANK_CAP} seed={7} size="lg" label={`Spend at ${Math.round(share * 100)}% of the budget`} />
              </div>
              <figcaption><Text mono size="xs" tone="tertiary">{share} of cap, {scheme === 'light' ? 'day' : 'night'}</Text></figcaption>
            </figure>
          )))}
        </div>
      </Story>

      <Story caption="CoreSample: the ledger as a mounted borer's core, a band per step as wide as it cost, a pencil dot every tenth step (two at fifty, three at a hundred), a flag on a held step, a break at a crash; the pointer a loupe over the bands. Three ledgers, at lg, by day and by night">
        <div className={s.stands}>
          {(['light', 'dark'] as const).flatMap((scheme) => CORE_LEDGERS.map(({ name, steps }) => (
            <figure key={`${scheme}-${name}`} className={s.stand}>
              <div className={s.tankFrame} data-scheme={scheme}>
                <CoreSample steps={steps} seed={7} size="lg" label={`A ledger of ${name}`} />
              </div>
              <figcaption><Text mono size="xs" tone="tertiary">{name}, {scheme === 'light' ? 'day' : 'night'}</Text></figcaption>
            </figure>
          )))}
        </div>
      </Story>

      <Story caption="Bench: one actor at work, the inbox's slips waiting in a tray, the one on the block read line by line, the replies piled in the outbox; a rise in waiting drops slips in from above, a step's end sends its replies. Three actors, at lg, by day and by night">
        <div className={s.stands}>
          {(['light', 'dark'] as const).flatMap((scheme) => BENCH_STATES.map(({ name, ...state }) => (
            <figure key={`${scheme}-${name}`} className={s.stand}>
              <div className={s.tankFrame} data-scheme={scheme}>
                <Bench {...state} seed={7} size="lg" label={`An actor ${name}`} />
              </div>
              <figcaption><Text mono size="xs" tone="tertiary">{name}: {state.waiting} waiting, {state.working ? 'working' : 'idle'}, {state.sent} sent, {scheme === 'light' ? 'day' : 'night'}</Text></figcaption>
            </figure>
          )))}
        </div>
      </Story>

      <Story caption="In a table: names and ids start, numbers end, on tabular figures">
        <table className={s.cells}>
          <thead>
            <tr>
              <th><Label>Actor</Label></th><th><Label>Id</Label></th><th><Label>Started</Label></th>
              <th className={s.end}><Label>Took</Label></th><th className={s.end}><Label>Steps</Label></th>
              <th className={s.end}><Label>Spent</Label></th><th className={s.end}><Label>Tokens in / out</Label></th>
            </tr>
          </thead>
          <tbody>
            <tr>
              <td><ActorName name="front" lane={1} /></td><td><Id id="b7c45e4d-1f" /></td><td><Time form="precise" at={at(16, 4, 17, 389)} /></td>
              <td className={s.end}><Duration ms={85_000} /></td><td className={s.end}><Num value={24} /></td>
              <td className={s.end}><Money micros={1200} /></td><td className={s.end}><Tokens inOut={[12_000, 1800]} tone="secondary" /></td>
            </tr>
            <tr>
              <td><ActorName name="draft-reply" lane={4} /></td><td><Id id="be62f103-77" /></td><td><Time form="precise" at={at(16, 4, 32, 414)} /></td>
              <td className={s.end}><Duration ms={830} /></td><td className={s.end}><Num value={1} /></td>
              <td className={s.end}><Money micros={100} /></td><td className={s.end}><Tokens inOut={[993, 164]} tone="secondary" /></td>
            </tr>
          </tbody>
        </table>
      </Story>
    </Stack>
  );
}

/** The space scale as tokens.css defines it, for display: [step, px]. */
const SPACE_SCALE = [
  ['px', 1], ['05', 2], ['1', 4], ['15', 6], ['2', 8], ['3', 12], ['4', 16], ['5', 20], ['6', 24], ['8', 32], ['10', 40], ['12', 48], ['16', 64], ['20', 80], ['24', 96],
] as const;

function SpaceStories() {
  return (
    <Stack gap="10">
      <Story caption="Space">
        <Stack gap="2">
          {SPACE_SCALE.map(([step, px]) => (
            <div key={step} className={s['space-row']}>
              <Text mono size="xs" tone="tertiary">--space-{step}</Text>
              <Text mono size="xs" tone="tertiary">{px}</Text>
              <span className={cn(s.bar, s[`bar-${step}`])} />
            </div>
          ))}
        </Stack>
      </Story>
      <Row gap="10" wrap align="start">
        <Story caption="Radii">
          <Row gap="5" align="start">
            <div className={s.swatch}><div className={cn(s.square, s['radius-control'])} /><Text mono size="xs" tone="tertiary">radius-control</Text></div>
            <div className={s.swatch}><div className={cn(s.square, s['radius-surface'])} /><Text mono size="xs" tone="tertiary">radius-surface</Text></div>
          </Row>
        </Story>
        <Story caption="Shadows">
          <Row gap="8" align="start" wrap>
            {['raise', 'float', 'modal'].map((d) => (
              <div key={d} className={s.swatch}><div className={cn(s.square, s.lifted, s[`shadow-${d}`])} /><Text mono size="xs" tone="tertiary">shadow-{d}</Text></div>
            ))}
          </Row>
        </Story>
      </Row>
    </Stack>
  );
}

function ButtonStories() {
  return (
    <Stack gap="8">
      <Story caption="In a page header: one primary, two secondary, one tertiary">
        <Row gap="2" wrap>
          <Button variant="primary" icon={Plus}>New session</Button>
          <Button icon={GitFork}>Fork</Button>
          <Button icon={LayoutGrid}>Open tiles</Button>
          <Button variant="tertiary" danger>Terminate</Button>
        </Row>
      </Story>
      {(['md', 'sm'] as const).map((size) => (
        <Story key={size} caption={`Variants, ${size}`}>
          <Row gap="2" wrap>
            <Button size={size} variant="primary">Primary</Button>
            <Button size={size}>Secondary</Button>
            <Button size={size} variant="tertiary">Tertiary</Button>
            <Button size={size} variant="primary" icon={Send}>With icon</Button>
            <Button size={size} icon={Refresh}>With icon</Button>
            <Button size={size} variant="tertiary" icon={Copy}>With icon</Button>
          </Row>
        </Story>
      ))}
      <Story caption="Danger: secondary and tertiary, never filled">
        <Row gap="2" wrap>
          <Button danger icon={Trash}>Delete</Button>
          <Button variant="tertiary" danger>Revoke</Button>
          <Button size="sm" danger>Delete</Button>
          <Button size="sm" variant="tertiary" danger>Revoke</Button>
        </Row>
      </Story>
      <Story caption="Disabled">
        <Row gap="2" wrap>
          <Button variant="primary" disabled>Primary</Button>
          <Button disabled>Secondary</Button>
          <Button variant="tertiary" disabled>Tertiary</Button>
        </Row>
      </Story>
      <Story caption="ActionBar: a page's verbs as one hairline toolbar, one, two and three verbs; a danger verb keeps its ink">
        <Row gap="6" wrap align="start">
          <ActionBar label="One verb"><Button danger icon={Stop}>Terminate</Button></ActionBar>
          <ActionBar label="Two verbs"><Button icon={Archive}>Archive</Button><Button danger icon={Stop}>Terminate</Button></ActionBar>
          <ActionBar label="Three verbs"><Button icon={GitFork}>Fork</Button><Button icon={Archive}>Archive</Button><Button danger icon={Stop}>Terminate</Button></ActionBar>
        </Row>
      </Story>
      <Story caption="IconButton, md and sm">
        <Row gap="2" wrap>
          <IconButton icon={Copy} label="Copy id" />
          <IconButton icon={Dots} label="More" />
          <IconButton icon={X} label="Close" />
          <IconButton icon={Copy} label="Copy id" size="sm" />
          <IconButton icon={Dots} label="More" size="sm" />
          <IconButton icon={X} label="Close" size="sm" disabled />
        </Row>
      </Story>
    </Stack>
  );
}

const STATUSES: [StatusTone, string][] = [['live', 'Running'], ['ok', 'Done'], ['warn', 'Waiting on approval'], ['bad', 'Failed'], ['neutral', 'Closed']];
const TAG_TONES: TagTone[] = ['neutral', 'accent', 'ok', 'warn', 'bad'];

function StatusStories() {
  return (
    <Stack gap="8">
      {(['md', 'sm'] as const).map((size) => (
        <Story key={size} caption={`Status, ${size}`}>
          <Row gap="6" wrap>
            {STATUSES.map(([tone, word]) => <Status key={tone} tone={tone} size={size}>{word}</Status>)}
          </Row>
        </Story>
      ))}
      <Story caption="Tag: neutral, named, each tone, mono">
        <Row gap="2" wrap>
          <Tag>front</Tag>
          <Tag name="ingress">latest</Tag>
          {TAG_TONES.map((t) => <Tag key={t} tone={t}>{t}</Tag>)}
          <Tag name="label" tone="accent">stable</Tag>
          <Tag mono>0ee431f0</Tag>
        </Row>
      </Story>
      <Story caption="Count">
        <Row gap="3">
          <Count>4</Count>
          <Count>128</Count>
          <Count tone="accent">2</Count>
        </Row>
      </Story>
    </Stack>
  );
}

function FieldStories() {
  const [name, setName] = useState('support-main');
  const [on, setOn] = useState(true);
  const [off, setOff] = useState(false);
  const [view, setView] = useState('own');
  const [range, setRange] = useState('1h');
  const ranges = [{ value: '15m', label: '15m' }, { value: '1h', label: '1h' }, { value: '24h', label: '24h' }, { value: '7d', label: '7d' }];
  return (
    <Stack gap="10">
      {(['md', 'sm'] as const).map((size) => (
        <Story key={size} caption={`TextInput in a Field, ${size}`}>
          <div className={s.fields}>
            <Field label="Name"><TextInput size={size} value={name} onChange={(e) => setName(e.target.value)} /></Field>
            <Field label="Budget" hint="In dollars, for the whole session."><TextInput size={size} placeholder="0.10" /></Field>
            <Field label="Partition" error="A partition is lowercase letters, digits and dashes."><TextInput size={size} defaultValue="Front Desk" /></Field>
            <Field label="Filter"><TextInput size={size} icon={Search} placeholder="Filter actors" /></Field>
            <Field label="Digest"><TextInput size={size} mono defaultValue="sha256:9f2c1e07" /></Field>
            <Field label="Created by"><TextInput size={size} disabled value="local" readOnly /></Field>
          </div>
        </Story>
      ))}
      <Story caption="Switch: off, on, disabled">
        <Row gap="6" wrap>
          <Switch label="Show tools" checked={off} onChange={setOff} />
          <Switch label="Follow the tail" checked={on} onChange={setOn} />
          <Switch label="Archived" checked={false} onChange={() => {}} disabled />
        </Row>
      </Story>
      <Story caption="Segmented, sm and md">
        <Row gap="6" wrap>
          <Segmented size="sm" label="Cost basis" options={[{ value: 'own', label: 'Own' }, { value: 'inclusive', label: 'Inclusive' }]} value={view} onChange={setView} />
          <Segmented label="Window" options={ranges} value={range} onChange={setRange} />
        </Row>
      </Story>
      <JsonInputStory />
    </Stack>
  );
}

/** A client tool's result schema for the JsonInput story. */
const RESULT_SCHEMA = {
  type: 'object',
  required: ['order', 'status'],
  additionalProperties: false,
  properties: { order: { type: 'string' }, status: { enum: ['placed', 'shipped', 'delivered'] } },
};

function JsonInputStory() {
  const [valid, setValid] = useState('{\n  "order": "A-20481",\n  "status": "shipped"\n}');
  const [invalid, setInvalid] = useState('{\n  "order": "A-20481",\n  "status": "lost"\n}');
  const [broken, setBroken] = useState('{\n  "order": "A-20481",\n');
  return (
    <Story caption="JsonInput: valid against its schema, a schema violation, a syntax error, read only">
      <div className={s.fields}>
        <JsonInput label="Answer" value={valid} onChange={setValid} schema={RESULT_SCHEMA} hint="Checked against lookup_order's result." lines={5} />
        <JsonInput label="Answer" value={invalid} onChange={setInvalid} schema={RESULT_SCHEMA} lines={5} />
        <JsonInput label="Body" value={broken} onChange={setBroken} lines={5} />
        <JsonInput label="Arguments" value={'{ "order": "A-20481" }'} onChange={() => {}} readOnly lines={2} />
      </div>
    </Story>
  );
}

/** A mixed set of cards for the CardGrid story: its size, then what it would hold. */
const CARD_SET: { cols: 1 | 2 | 3; rows: 1 | 2; label: string; value: string }[] = [
  { cols: 2, rows: 2, label: 'Spent of cap', value: '$0.0023' },
  { cols: 1, rows: 2, label: 'Tokens', value: '14k' },
  { cols: 1, rows: 1, label: 'Steps', value: '36' },
  { cols: 1, rows: 1, label: 'Errors', value: '1' },
  { cols: 1, rows: 1, label: 'Actors', value: '5' },
  { cols: 1, rows: 1, label: 'Held', value: '1' },
  { cols: 2, rows: 1, label: 'Turn', value: 'front, turn 5' },
];

/** The CardGrid at three widths, so the packing shows: dense fills the holes, spans clamp to the columns there are. */
function CardGridStories() {
  return (
    <Story caption="CardGrid: N cards in column and row increments, packed dense in their order; at three widths (spans clamp under two and three columns)">
      <Stack gap="8">
        {(['wide', 'mid', 'narrow'] as const).map((w) => (
          <div key={w} className={s[`cardFrame-${w}`]}>
            <CardGrid label={`Cards, ${w}`}>
              {CARD_SET.map((c) => (
                <Card key={c.label} cols={c.cols} rows={c.rows}>
                  <Panel surface="panel" padding="md" label={c.label}>
                    <Figure size={c.cols === 2 && c.rows === 2 ? 'lg' : 'sm'} label={c.label} value={c.value} sub={`${c.cols} × ${c.rows}`} />
                  </Panel>
                </Card>
              ))}
            </CardGrid>
          </div>
        ))}
      </Stack>
    </Story>
  );
}

/** The rail's ground, both sources at the rail's size, by day and by night, under a nav's text so its legibility shows. */
function RingsStories() {
  return (
    <Story caption="RingsGround: the drawn arcs and the owner's engraving, at the rail's size, by day and by night">
      <Row gap="6" wrap align="start">
        {(['light', 'dark'] as const).flatMap((scheme) => (['drawn', 'engraving'] as const).map((source) => (
          <Stack key={`${scheme}-${source}`} gap="2">
            <div className={s.ringsFrame} data-scheme={scheme}>
              <RingsGround source={source} />
              <Stack gap="4">
                {['Overview', 'Topology', 'Activity', 'Chat', 'Ledger', 'Quality', 'Diagnostics'].map((n) => <Text key={n} size="base">{n}</Text>)}
              </Stack>
            </div>
            <Text mono size="xs" tone="tertiary">{source}, {scheme === 'light' ? 'day' : 'night'}</Text>
          </Stack>
        )))}
      </Row>
    </Story>
  );
}

function PanelStories() {
  const surfaces = [['panel', 'Panel'], ['well', 'Well'], ['none', 'None']] as const;
  return (
    <div className={s.panels}>
      {surfaces.map(([surface, name]) => (
        <Panel key={surface} surface={surface} title={`Surface ${name.toLowerCase()}`} actions={<Button size="sm" variant="tertiary">Edit</Button>}>
          <Stack gap="1">
            <Text>Model roles: chat on qwen3-30b, judge on sonnet.</Text>
            <Text tone="secondary">Changed in configuration #7, two hours ago.</Text>
          </Stack>
        </Panel>
      ))}
    </div>
  );
}

/**
 * The Drawer, closed until asked, in its one composition: the whole (every
 * part: the head with its id tag, state, Open page and tabs; facts, figures,
 * a list and a document; the verbs in the foot) and the bare (a head and one
 * section of facts).
 */
function DrawerStories() {
  const q = useQueryState();
  const open = q.get('drawer');
  const [tab, setTab] = useState('commit');
  const close = () => q.close('drawer');
  return (
    <Stack gap="2">
      <Text tone="secondary">A child&apos;s above-the-fold over its parent; Escape, the scrim or the close control shut it. Verbs live only in the foot.</Text>
      <Row gap="2">
        <Button size="sm" onClick={() => q.set({ drawer: 'whole' })}>The whole composition</Button>
        <Button size="sm" variant="tertiary" onClick={() => q.set({ drawer: 'bare' })}>The bare one</Button>
      </Row>
      <Drawer open={open === 'whole'} onClose={close}>
        <DrawerHead kind="Step" title="Step 20" id="5f0c2e1a-9b7d-4c3e-8a21-7d4e9f1b2c30" state={<Status tone="warn">Held</Status>} page={{ href: '#drawer' }}>
          <DrawerTabs label="The step's view" value={tab} onChange={setTab} options={[{ value: 'commit', label: 'Commit' }, { value: 'trace', label: 'Trace' }]} />
        </DrawerHead>
        <DrawerBody>
          <DrawerSection>
            <Text as="p" tone="secondary">lookup-order called lookup_order; held for approval, asked of support.</Text>
          </DrawerSection>
          <DrawerSection title="Facts">
            <DrawerFacts>
              <DrawerFact name="Actor"><ActorName name="lookup-order" lane={2} /></DrawerFact>
              <DrawerFact name="Turn"><Text tnum>turn 4 · its step 2</Text></DrawerFact>
              <DrawerFact name="Committed on"><EntityRef kind="node" id="node-a" /></DrawerFact>
            </DrawerFacts>
          </DrawerSection>
          <DrawerSection title="Figures">
            <DrawerFigures>
              <Figure size="sm" label="Cost" value="$0.0042" sub="the model call" />
              <Figure size="sm" label="Tokens" value="1,204" sub="in and out" />
              <Figure size="sm" label="Latency" value="1.8s" sub="the step" />
            </DrawerFigures>
          </DrawerSection>
          <DrawerSection title="Sent" aside={<Text size="xs" tone="tertiary" tnum>2</Text>}>
            <DrawerList label="Sent">
              <li><Text mono weight="medium">reply</Text> <Text tone="secondary">→ front</Text></li>
              <li><Text mono weight="medium">note</Text> <Text tone="secondary">→ the outside</Text></li>
            </DrawerList>
          </DrawerSection>
          <DrawerDocument label="Arguments" value={{ order: 'A-20481', refund: true }} />
        </DrawerBody>
        <DrawerFoot label="Step actions" note="A fork is taken where a write ends; this step is inside one.">
          <Button icon={GitFork} disabled>Fork from here</Button>
          <Button>Try a change…</Button>
          <Button>Keep as case…</Button>
        </DrawerFoot>
      </Drawer>
      <Drawer open={open === 'bare'} onClose={close}>
        <DrawerHead kind="Node" title="node-a" state={<Status tone="live">Up</Status>} />
        <DrawerBody>
          <DrawerSection title="Facts">
            <DrawerFacts>
              <DrawerFact name="Version"><Text>0.4.2</Text></DrawerFact>
              <DrawerFact name="Host"><Text mono>arbor-1.local</Text></DrawerFact>
              <DrawerFact name="Heard"><Text>2s ago</Text></DrawerFact>
            </DrawerFacts>
          </DrawerSection>
        </DrawerBody>
      </Drawer>
    </Stack>
  );
}

const PLAN: [string, string[], boolean][] = [
  ['Tokens and atoms (built)', ['Text', 'Label', 'Title', 'Figure', 'Stack', 'Row', 'Button', 'IconButton', 'ActionBar', 'KindMark', 'Tooltip', 'TreeBranch', 'Status', 'Tag', 'Count', 'Field', 'TextInput', 'Switch', 'Segmented', 'Panel', 'Icon'], true],
  ['Values (built)', ['Id', 'Ref', 'Time', 'Duration', 'Money', 'Tokens', 'Bytes', 'Num', 'ActorName', 'Participant', 'Ring', 'Core'], true],
  ['Controls', ['Select', 'Picker', 'Checkbox', 'Textarea', 'NumberInput', 'FilterChip', 'Menu', 'Tooltip', 'Popover', 'Confirm'], false],
  ['Layouts (built)', ['CardGrid', 'Card'], true],
  ['Blocks', ['Fact list', 'Meter', 'Tabs', 'Notice', 'Empty', 'Loading and error states', 'Toast', 'Disclosure', 'Code and JSON', 'Diff', 'Prose', 'Legend', 'Sparkline'], false],
  ['Composites', ['DataTable', 'PageHeader', 'Section', 'Rail', 'Drawer', 'Modal', 'SplitPane', 'Toolbar', 'Timeline', 'Conversation', 'Composer', 'Graph', 'FlameGraph', 'LogTail', 'KeyList', 'ChangeReview', 'EvalGrid'], false],
  ['Pages', ['Shell', 'List page', 'Detail page', 'Workbench', 'Review', 'Editor', 'Sign-in'], false],
];

function NextStories() {
  return (
    <Stack gap="6">
      {PLAN.map(([tier, names, built]) => (
        <Stack key={tier} gap="2">
          <Label>{tier}</Label>
          <Row gap="15" wrap>
            {names.map((n) => <Tag key={n} tone={built ? 'ok' : 'neutral'}>{n}</Tag>)}
          </Row>
        </Stack>
      ))}
    </Stack>
  );
}
