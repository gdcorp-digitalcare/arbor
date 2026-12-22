// A session's topology view and an actor's, both sources side by side, for useView.
import { sessionTopology as apiTopology } from './api/topology';
import { sessionActor as apiActor } from './api/actor';
import { sessionActor as mockActor, sessionTopology as mockTopology } from './mock/topology';
import type { Loaders } from './useView';
import type { SessionActorRead, SessionTopologyView } from './topologyViews';

export const topologyLoaders = (app: string, id: string): Loaders<SessionTopologyView> => ({
  mock: () => mockTopology(id),
  api: () => apiTopology(app, id),
});

export const actorLoaders = (app: string, id: string, name: string): Loaders<SessionActorRead> => ({
  mock: () => mockActor(id, name),
  api: () => apiActor(app, id, name),
});
