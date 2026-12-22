// A session's chat view (view/chat), both sources side by side, for useView.
// The API source reads the node's view/chat (api/chat.ts).
import { sessionChat as apiChat } from './api/chat';
import { sessionChat } from './mock/chat';
import type { Loaders } from './useView';
import type { SessionChatView } from './chatViews';

export const chatLoaders = (app: string, id: string): Loaders<SessionChatView> => ({
  mock: () => sessionChat(id),
  api: () => apiChat(app, id),
});
