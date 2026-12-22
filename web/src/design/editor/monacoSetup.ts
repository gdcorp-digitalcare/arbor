// Monaco for the kit, bundled locally (the monaco-editor package through Vite,
// no CDN) with its editor and JSON workers, and @monaco-editor/react pointed
// at that instance. Imported only from the lazily loaded editor chunk
// (MonacoJson.tsx).
import * as monaco from 'monaco-editor';
import { loader } from '@monaco-editor/react';
import EditorWorker from 'monaco-editor/editor/editor.worker.js?worker';
import JsonWorker from 'monaco-editor/language/json/json.worker.js?worker';
import TsWorker from 'monaco-editor/language/typescript/ts.worker.js?worker';

const env = self as unknown as { MonacoEnvironment?: { getWorker(id: string, label: string): Worker } };
if (!env.MonacoEnvironment) {
  env.MonacoEnvironment = {
    getWorker(_id: string, label: string): Worker {
      if (label === 'typescript' || label === 'javascript') return new TsWorker();
      if (label === 'json') return new JsonWorker();
      return new EditorWorker();
    },
  };
}

loader.config({ monaco });

export type MonacoApi = typeof monaco;
export { monaco };
