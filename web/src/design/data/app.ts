// An app's views, both sources side by side, for useView.
import { appOverview as apiOverview } from './api/app';
import { appOverview as mockOverview } from './mock/app';
import { appSessions as apiSessions } from './api/sessions';
import { appSessions as mockSessions } from './mock/sessions';
import { appDeployments as apiDeployments } from './api/deployments';
import { appDeployments as mockDeployments } from './mock/deployments';
import type { Loaders } from './useView';
import type { AppOverviewView } from './appViews';
import type { SessionsQuery, SessionsView } from './sessionsViews';
import type { DeploymentsView } from './deploymentsViews';

export const appOverviewLoaders = (name: string): Loaders<AppOverviewView> => ({
  mock: () => mockOverview(name),
  api: () => apiOverview(name),
});

export const appSessionsLoaders = (name: string, query: SessionsQuery = {}): Loaders<SessionsView> => ({
  mock: () => mockSessions(name, query),
  api: () => apiSessions(name, query),
});

export const appDeploymentsLoaders = (name: string): Loaders<DeploymentsView> => ({
  mock: () => mockDeployments(name),
  api: () => apiDeployments(name),
});
