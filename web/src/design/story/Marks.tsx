import type { ReactNode } from 'react';
import { ActorName, Button, Icon, Id, Label, Row, Stack, Status, Tag, Text, Time, Title } from '..';
import { Archive, Stop, Trash, type IconGlyph } from '../icons';
import { HazardTag, IdTag } from '../marks';
import s from './Marks.module.css';

/**
 * The marks' stories: each three ways in one row (the glyph alone at 16 and
 * 20, the console row it would sit in beside the row as it is now, and one
 * line of what it means). The rule: a drawing of data (Ring, Core) or an icon
 * obvious at first sight; a mark that needs the line to be read is cut.
 */
export function MarkStories() {
  return (
    <div className={s.marks} role="table" aria-label="The lexicon">
      <div className={s.head} role="row">
        <span role="columnheader"><Label>Glyph</Label></span>
        <span role="columnheader"><Label>In its row, then as it is now</Label></span>
        <span role="columnheader"><Label>What it means</Label></span>
      </div>

      <Mark name="Hazard tag" glyphs={[HazardTag]} means="Needs a human: a held call, a park or a failure, hung on the actor until someone acts.">
        <Was label="Hazard tag">
          <Stack gap="2">
            <Event held={<span className={s.held}><Icon icon={HazardTag} size="md" />held for approval</span>} />
            <InboxRow lead={<Icon icon={HazardTag} size="md" />} />
          </Stack>
        </Was>
        <Was label="now" now>
          <Stack gap="2">
            <Event held={<Tag tone="warn">held for approval</Tag>} />
            <InboxRow />
          </Stack>
        </Was>
      </Mark>

      <Mark name="Tag" glyphs={[]} tags means="The id as the thing's identity, nailed to it, not a cell in a table.">
        <Was label="IdTag">
          <Row gap="3" align="center" wrap><Title level="page">support-main</Title><IdTag id={SESSION} size="md" /><Status tone="live">Running</Status></Row>
        </Was>
        <Was label="now" now>
          <Row gap="3" align="center" wrap><Title level="page">support-main</Title><Id id={SESSION} size="sm" /><Status tone="live">Running</Status></Row>
        </Was>
      </Mark>

      <Mark name="Terminate" glyphs={[Stop]} means="Terminate: the stop square, the established symbol for ending a run (scissors were cut 2026-11-08: they read as cutting, not stopping); everything the actor carries goes with it.">
        <Was label="the stop square"><Button variant="tertiary" danger icon={Stop}>Terminate</Button></Was>
        <Was label="now" now><Button variant="tertiary" danger icon={Trash}>Terminate</Button></Was>
      </Mark>

      <Mark name="Archived" glyphs={[Archive]} means="Archived: the ledger has left the live tables and been boxed into one file; it reads, it does not grow.">
        <Was label="Archive box"><SessionRow archived /></Was>
        <Was label="Closed, now" now><SessionRow /></Was>
      </Mark>
    </div>
  );
}

const SESSION = '0ee431f0-8d2a-4c1e-9b7f-3a6c5d2e1f00';

/** One mark's row: its name, the glyphs at 16 and 20, the context, the line. */
function Mark({ name, glyphs, tags, means, children }: { name: string; glyphs: IconGlyph[]; tags?: boolean; means: string; children: ReactNode }) {
  return (
    <div className={s.row} role="row">
      <div className={s.alone} role="cell" id={`mark-${name.split(/[ ,]/)[0]!.toLowerCase()}`}>
        <Text weight="medium">{name}</Text>
        {tags ? (
          <Stack gap="2" align="start"><IdTag id={SESSION} /><IdTag id={SESSION} size="md" /></Stack>
        ) : (
          <Stack gap="2">
            {(['md', 'lg'] as const).map((size) => (
              <Row key={size} gap="3" align="center">
                {glyphs.map((g, i) => <span key={i} className={s.glyph}><Icon icon={g} size={size} /></span>)}
                <Text mono size="2xs" tone="tertiary">{size === 'md' ? 16 : 20}</Text>
              </Row>
            ))}
          </Stack>
        )}
      </div>
      <div className={s.context} role="cell">{children}</div>
      <div className={s.means} role="cell"><Text tone="secondary">{means}</Text></div>
    </div>
  );
}

/** One version of a row: the mark's, then the row as it is now, in a quieter frame. */
function Was({ label, now, children }: { label: string; now?: boolean; children: ReactNode }) {
  return (
    <div className={s.version} data-now={now || undefined}>
      <Label>{label}</Label>
      <div className={s.sample}>{children}</div>
    </div>
  );
}

/** The Activity row of the held call (the Workbench's). */
function Event({ held }: { held: ReactNode }) {
  return (
    <div className={s.event}>
      <Time form="precise" at={new Date(2026, 10, 7, 16, 4, 20, 28)} size="xs" />
      <ActorName name="lookup-order" lane={3} />
      <span className={s.what}><Text>called</Text> <Text tone="secondary">lookup_order</Text></span>
      {held}
    </div>
  );
}

/** The shell's inbox row for the same call. */
function InboxRow({ lead }: { lead?: ReactNode }) {
  return (
    <div className={s.inbox}>
      {lead}
      <Text tone="secondary">support</Text>
      <Id id={SESSION} />
      <Text truncate>lookup-order held lookup_order for approval</Text>
      <Text size="xs" tone="tertiary">2m</Text>
    </div>
  );
}

/** A sessions list row for the archived nightly. */
function SessionRow({ archived }: { archived?: boolean }) {
  return (
    <div className={s.session}>
      {archived ? <span className={s.season}><Icon icon={Archive} size="sm" /></span> : <Status tone="neutral">Closed</Status>}
      <Text weight="medium">support-nightly</Text>
      <Id id="51e2d8f0-2c4b-4a1d-8e7f-9a0b1c2d3e4f" />
      <Text tone="secondary">· archived · 3d ago</Text>
    </div>
  );
}
