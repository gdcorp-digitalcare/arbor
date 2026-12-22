// The Spend views, both sources side by side, for useView.
import { appSpend as apiApp, envSpend as apiEnv } from './api/spend';
import { appSpend as mockApp, envSpend as mockEnv } from './mock/spend';
import type { Loaders } from './useView';
import type { AppSpendRead, EnvSpendView, SpendCut, SpendWindow } from './spendViews';

export const envSpendLoaders = (window: SpendWindow): Loaders<EnvSpendView> => ({
  mock: () => mockEnv(window),
  api: () => apiEnv(window),
});

export const appSpendLoaders = (name: string, window: SpendWindow, cut: SpendCut): Loaders<AppSpendRead> => ({
  mock: () => mockApp(name, window, cut),
  api: () => apiApp(name, window, cut),
});
