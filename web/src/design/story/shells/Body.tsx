/*
 * The content each shell variant frames, one body per level, shared so the
 * variants differ only in their navigation. Deliberately plain: a few rows in
 * the kit's atoms and values, enough to show what the shell leaves room for.
 * Not a page design; the pages come one job at a time.
 */
import { Label, Panel, Row, Stack, Status, Text, Title, type StatusTone } from '../..';
import { ActorName, Id, Money, Num, type Lane } from '../..';
import { app, environment, session, type Level } from './fixture';

export function Body({ level }: { level: Level }) {
  if (level === 'environment') return <NodeBody />;
  if (level === 'app') return <AppBody />;
  return <SessionBody />;
}

/** The environment: aggregates by app, then what needs me across apps. */
function NodeBody() {
  return (
    <Stack gap="8">
      <Stack gap="3">
        <Label>Apps</Label>
        {environment.apps.map((a) => (
          <Row key={a.name} gap="6" justify="between">
            <Text weight="medium">{a.name}</Text>
            <Row gap="6">
              <Text tone="secondary"><Num value={a.live} unit="live" /></Text>
              <Text tone="secondary">{a.month} this month</Text>
              <Text tone="tertiary" mono size="xs">{a.ingress}</Text>
            </Row>
          </Row>
        ))}
      </Stack>
      <Panel title="Needs me">
        <Stack gap="2">
          {environment.inbox.map((i) => (
            <Row key={i.session + i.what} gap="4" justify="between">
              <Row gap="3">
                <Text tone="secondary">{i.app}</Text>
                <Id id={i.session} />
                <Text>{i.what}</Text>
              </Row>
              <Text tone="tertiary" size="xs">{i.since}</Text>
            </Row>
          ))}
        </Stack>
      </Panel>
    </Stack>
  );
}

/** The app: its recent sessions. */
function AppBody() {
  const tone = (state: string): StatusTone => (state === 'Running' ? 'live' : state === 'Done' ? 'ok' : 'neutral');
  return (
    <Stack gap="3">
      <Row gap="3" align="baseline"><Title level="section">Sessions</Title><Text tone="tertiary" size="xs">recent first</Text></Row>
      {app.sessions.map((s) => (
        <Row key={s.id} gap="6" justify="between">
          <Row gap="3"><Text weight="medium">{s.label}</Text><Id id={s.id} /></Row>
          <Row gap="6"><Status tone={tone(s.state)} size="sm">{s.state}</Status><Money micros={Number(s.spend.slice(1)) * 1e6} /></Row>
        </Row>
      ))}
    </Stack>
  );
}

/** The session: its actors, a reduced form of the Workbench's table. */
function SessionBody() {
  const rows: { name: string; lane: Lane; tone: StatusTone; state: string; spend: number; steps: number }[] = [
    { name: 'front', lane: 1, tone: 'live', state: 'Running', spend: 1200, steps: 24 },
    { name: 'triage', lane: 2, tone: 'ok', state: 'Done', spend: 700, steps: 9 },
    { name: 'lookup-order', lane: 3, tone: 'warn', state: 'Waiting on approval', spend: 300, steps: 3 },
    { name: 'draft-reply', lane: 4, tone: 'bad', state: 'Failed', spend: 100, steps: 1 },
    { name: 'archivist', lane: 5, tone: 'neutral', state: 'Closed', spend: 0, steps: 0 },
  ];
  return (
    <Stack gap="3">
      <Row gap="3" align="baseline"><Title level="section">{session.label}</Title><Id id={session.id} /><Status tone="live" size="sm">{session.state}</Status></Row>
      {rows.map((r) => (
        <Row key={r.name} gap="6" justify="between">
          <ActorName name={r.name} lane={r.lane} />
          <Row gap="6"><Status tone={r.tone} size="sm">{r.state}</Status><Num value={r.steps} unit="steps" /><Money micros={r.spend} /></Row>
        </Row>
      ))}
    </Stack>
  );
}
