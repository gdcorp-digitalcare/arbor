// An app's Revisions views, both sources side by side, for useView.
import * as api from './api/revisions';
import * as mock from './mock/revisions';
import type { Loaders } from './useView';
import type { CompareView, ReleaseView, ReleasesView, RevisionView, RevisionsView } from './revisionsViews';

export const revisionsLoaders = (app: string): Loaders<RevisionsView> => ({
  mock: () => mock.revisionsList(app),
  api: () => api.revisionsList(app),
});

export const revisionLoaders = (app: string, number: string): Loaders<RevisionView> => ({
  mock: () => mock.revision(app, number),
  api: () => api.revision(app, number),
});

export const compareLoaders = (app: string, a: string, b: string): Loaders<CompareView> => ({
  mock: () => mock.compare(app, a, b),
  api: () => api.compare(app, a, b),
});

export const releasesLoaders = (app: string): Loaders<ReleasesView> => ({
  mock: () => mock.releases(app),
  api: () => api.releases(app),
});

export const releaseLoaders = (app: string, version: string): Loaders<ReleaseView> => ({
  mock: () => mock.release(app, version),
  api: () => api.release(app, version),
});
