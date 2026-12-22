// The JSON editor inside JsonInput: Monaco with its JSON worker, the schema
// (when given) registered for this editor's model only, the kit's theme, and
// the worker's markers reported back as errors. Loaded lazily by JsonInput:
// this chunk carries Monaco.
import Editor from '@monaco-editor/react';
import { useEffect, useId, useRef, useState } from 'react';
import { monaco, type MonacoApi } from './monacoSetup';
import { kitTheme } from './theme';
import { markersToErrors, parseErrors, type JsonError } from './jsonErrors';
import s from './MonacoJson.module.css';

export interface MonacoJsonProps {
  value: string;
  onChange: (text: string) => void;
  schema?: object;
  onErrors: (errors: JsonError[]) => void;
  lines: number;
  readOnly?: boolean;
  label: string;
}

type SchemaEntry = { uri: string; fileMatch?: string[]; schema?: unknown };

/** Registers (or, with schema null, removes) this model's schema, keeping every other entry the JSON worker holds. */
function registerSchema(m: MonacoApi, modelUri: string, schema: object | null) {
  const d = m.json.jsonDefaults;
  const uri = `${modelUri}.schema.json`;
  const others = (d.diagnosticsOptions.schemas ?? []).filter((e: SchemaEntry) => e.uri !== uri && !(e.fileMatch ?? []).includes(modelUri));
  d.setDiagnosticsOptions({
    ...d.diagnosticsOptions,
    validate: true,
    allowComments: false,
    enableSchemaRequest: false,
    schemaValidation: 'error',
    schemas: schema ? [...others, { uri, fileMatch: [modelUri], schema }] : others,
  });
}

export default function MonacoJson({ value, onChange, schema, onErrors, lines, readOnly, label }: MonacoJsonProps) {
  const id = useId().replace(/[^a-zA-Z0-9]/g, '');
  const modelUri = `inmemory://arbor-kit/json-${id}.json`;
  const host = useRef<HTMLDivElement>(null);
  const [theme, setTheme] = useState<string>();
  const report = useRef(onErrors);
  report.current = onErrors;

  // the theme from the roles where the editor sits (day or night)
  useEffect(() => {
    if (host.current) setTheme(kitTheme(monaco, host.current));
  }, []);

  // the schema for this model only; gone with the editor
  useEffect(() => {
    registerSchema(monaco, modelUri, schema ?? null);
    return () => registerSchema(monaco, modelUri, null);
  }, [modelUri, schema]);

  // the worker's markers on this model, as errors; JSON.parse until the worker first answers
  useEffect(() => {
    report.current(parseErrors(value));
    const uri = monaco.Uri.parse(modelUri);
    const sub = monaco.editor.onDidChangeMarkers((uris) => {
      if (!uris.some((u) => u.toString() === uri.toString())) return;
      const model = monaco.editor.getModel(uri);
      const markers = monaco.editor.getModelMarkers({ resource: uri });
      const syntax = model ? parseErrors(model.getValue()) : [];
      report.current(markers.length > 0 ? markersToErrors(markers) : syntax);
    });
    return () => sub.dispose();
  }, [modelUri]); // eslint-disable-line react-hooks/exhaustive-deps

  const height = `calc(${lines} * 1.5em + 1em)`;
  return (
    <div ref={host} className={s.frame} aria-label={label}>
      <Editor
        height={height}
        language="json"
        path={modelUri}
        value={value}
        theme={theme}
        onChange={(v) => onChange(v ?? '')}
        options={{
          readOnly,
          minimap: { enabled: false },
          lineNumbers: 'on',
          lineNumbersMinChars: 2,
          folding: false,
          glyphMargin: false,
          scrollBeyondLastLine: false,
          renderLineHighlight: 'line',
          fontSize: 12,
          tabSize: 2,
          wordWrap: 'on',
          automaticLayout: true,
          overviewRulerLanes: 0,
          scrollbar: { verticalScrollbarSize: 8, horizontalScrollbarSize: 8 },
          // the suggest and hover widgets as fixed layers, so the frame's overflow and a drawer's scrolling body never clip them
          fixedOverflowWidgets: true,
          ariaLabel: label,
        }}
      />
    </div>
  );
}
