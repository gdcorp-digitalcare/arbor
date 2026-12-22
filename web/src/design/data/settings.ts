// The two Settings views, both sources side by side, for useView.
//
// The API source: an app's view/settings and the environment's views/settings,
// both on the node (api/settings.ts).
import { appSettings as apiApp, envSettings as apiEnv } from './api/settings';
import { appSettings as mockApp, envSettings as mockEnv } from './mock/settings';
import type { Loaders } from './useView';
import type { AppSettingsPage, EnvSettingsView } from './settingsViews';

export const envSettingsLoaders: Loaders<EnvSettingsView> = {
  mock: () => mockEnv(),
  api: () => apiEnv(),
};

export const appSettingsLoaders = (name: string): Loaders<AppSettingsPage> => ({
  mock: () => mockApp(name),
  api: () => apiApp(name),
});
