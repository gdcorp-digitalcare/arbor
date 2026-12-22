// An interrupted call on every needs list, against the bodies a real node
// serves (testdata/views/*.interrupted.operator.json, written by
// web_fixtures_test.go; docs/console-handoff.md 2026-11-13, console ask S21):
// each carries `interrupted: true` on its held approval, and its mapper keeps
// it, with the runtime's prompt as the reason.
import { describe, expect, it } from 'vitest';
import { sessionOverviewOf } from '../session';
import { sessionActorOf } from '../actor';
import { appOverviewOf } from '../app';
import { envAppsOf, envHomeOf } from '../env';
import { appSessionsOf } from '../sessions';
import type { WireAppSessions } from '../appWire';
import sessionsJson from '../__fixtures__/view-app-sessions-care.json';
import type { WireSessionOverview, WireAppOverview, WireNeed } from '../wire';
import type { WireSessionActorView } from '../journalWire';
import type { WireEnvApps, WireEnvHomeServed } from '../envWire';
import overview from '../../../../../../testdata/views/view.overview.interrupted.operator.json';
import actor from '../../../../../../testdata/views/view.actor.interrupted.operator.json';
import app from '../../../../../../testdata/views/view.app.overview.interrupted.operator.json';
import apps from '../../../../../../testdata/views/views.apps.interrupted.operator.json';
import home from '../../../../../../testdata/views/views.home.interrupted.operator.json';

const asked = { kind: 'held', reason: 'approval', interrupted: true, callId: 'call-9-1', call: 'charge', mayAnswer: true };
const prompt = expect.stringContaining('was in flight when the node restarted');

describe('an interrupted call on the needs lists the node serves', () => {
  it('the session\'s view/overview needs me', () => {
    const w = overview as unknown as WireSessionOverview;
    expect(w.needs_me[0]!.interrupted).toBe(true);
    expect(sessionOverviewOf(w).needsMe[0]).toMatchObject({ ...asked, prompt });
  });

  it('the actor page\'s needs', () => {
    const v = sessionActorOf(actor as unknown as WireSessionActorView);
    expect(v.needs?.[0]).toMatchObject({ ...asked, prompt });
  });

  it('the app\'s view/overview needs me, with its session', () => {
    const v = appOverviewOf(app as unknown as WireAppOverview);
    expect(v.needsMe[0]).toMatchObject({ ...asked, prompt });
    expect(v.needsMe[0]!.session.id).toBeTruthy();
  });

  it('views/apps\' sessions items', () => {
    const v = envAppsOf(apps as unknown as WireEnvApps);
    expect(v.apps[0]!.items!.sessions[0]).toMatchObject({ ...asked, prompt });
  });

  it('views/home\'s needs me', () => {
    const v = envHomeOf(home as unknown as WireEnvHomeServed);
    expect(v.needsMe[0]).toMatchObject({ ...asked, prompt });
  });
});

describe('view/sessions rows', () => {
  // no served sessions body holds one: the need the node served on the overview goes on a row of a served listing
  it('keep an interrupted need on the row (the shared need mapper)', () => {
    const need = (overview as unknown as { needs_me: WireNeed[] }).needs_me[0]!;
    const w = sessionsJson as unknown as WireAppSessions;
    const v = appSessionsOf({ ...w, rows: w.rows.map((r, i) => (i === 0 ? { ...r, needs_me: [need] } : r)) });
    expect(v.rows[0]!.needsMe[0]).toMatchObject({ ...asked, prompt, session: { id: w.rows[0]!.id } });
  });
});
