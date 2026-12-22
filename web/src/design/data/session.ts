// A session's views, both sources side by side, for useView.
import { sessionOverview as apiOverview } from './api/session';
import { sessionOverview as mockOverview } from './mock/session';
import type { Loaders } from './useView';
import type { SessionOverviewView } from './views';

export const overviewLoaders = (app: string, id: string): Loaders<SessionOverviewView> => ({
  mock: () => mockOverview(id),
  api: () => apiOverview(app, id),
});
