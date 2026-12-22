// The console's entry: the router at Vite's base (/ui/), the query cache the
// pages' views share, and two doors: the kit's story page at /kit (loaded only
// when opened; it needs no node), the console everywhere else.
import { lazy, StrictMode, Suspense } from 'react';
import { createRoot } from 'react-dom/client';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Router, useRoute } from 'wouter';
import Console from './design/console/Console';
import { CONSOLE_BASE } from './infra/api';

const KitPage = lazy(() => import('./design/story/KitPage'));

const queryClient = new QueryClient({ defaultOptions: { queries: { retry: 1, refetchOnWindowFocus: false, staleTime: 5_000 } } });

function Root() {
  const [kit] = useRoute('/kit');
  return kit ? <Suspense fallback={null}><KitPage /></Suspense> : <Console />;
}

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <QueryClientProvider client={queryClient}>
      <Router base={CONSOLE_BASE.replace(/\/$/, '')}>
        <Root />
      </Router>
    </QueryClientProvider>
  </StrictMode>,
);
