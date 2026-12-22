// The environment's views, both sources side by side, for useView.
import { envApps as apiApps, envAttention as apiAttention, envHome as apiHome, envNodes as apiNodes } from './api/env';
import { envApps as mockApps, envAttention as mockAttention, envHome as mockHome, envNodes as mockNodes } from './mock/env';
import type { Loaders } from './useView';
import type { EnvAppsQuery, EnvAppsView, EnvAttentionView, EnvHomeView, EnvNodesRead } from './envViews';

export const envHomeLoaders: Loaders<EnvHomeView> = {
  mock: () => mockHome(),
  api: () => apiHome(),
};

export const envAttentionLoaders: Loaders<EnvAttentionView> = {
  mock: () => mockAttention(),
  api: () => apiAttention(),
};

/** views/apps: every app, or one (`app`) with the items behind its tally (the Apps page's drawer). */
export const envAppsLoaders = (query: EnvAppsQuery = {}): Loaders<EnvAppsView> => ({
  mock: () => mockApps(query),
  api: () => apiApps(query),
});

export const envNodesLoaders: Loaders<EnvNodesRead> = {
  mock: () => mockNodes(),
  api: () => apiNodes(),
};
