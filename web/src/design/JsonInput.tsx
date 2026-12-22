import { Component, lazy, Suspense, useCallback, useEffect, useId, useRef, useState, type ReactNode } from 'react';
import { Label } from './Text';
import { parseErrors, summarize, type JsonError } from './editor/jsonErrors';
import s from './JsonInput.module.css';

/** Monaco, the large chunk: loaded when a JsonInput first mounts, never on the console's first paint. */
const MonacoJson = lazy(() => import('./editor/MonacoJson'));

export interface JsonInputProps {
  label: string;
  /** The document as text. */
  value: string;
  onChange: (text: string) => void;
  /** A JSON Schema the document must meet; violations show inline (Monaco's JSON worker) and in the error slot. */
  schema?: object;
  /** Every change of what is wrong (empty: valid), so a form can hold its submit while the document is invalid. */
  onValidate?: (errors: JsonError[]) => void;
  /** Tertiary help under the editor, shown while there is no error. */
  hint?: ReactNode;
  /** The editor's height in lines (default 8). */
  lines?: number;
  readOnly?: boolean;
}

/**
 * An atom: a labelled JSON editor, with Field's semantics (the label above, a
 * hint or the first error below). Monaco with syntax highlighting and, given a
 * schema, the schema's checks inline; a plain textarea while Monaco loads and
 * if it fails to load, which checks syntax only. The value is text: the form
 * parses it when it submits.
 */
export function JsonInput({ label, value, onChange, schema, onValidate, hint, lines = 8, readOnly }: JsonInputProps) {
  const noteId = useId();
  const [errors, setErrors] = useState<JsonError[]>(() => parseErrors(value));
  const report = useRef(onValidate);
  report.current = onValidate;
  const onErrors = useCallback((e: JsonError[]) => {
    setErrors(e);
    report.current?.(e);
  }, []);
  const error = summarize(errors);
  const note = error ?? hint;
  const plain = <PlainJson label={label} value={value} onChange={onChange} onErrors={onErrors} lines={lines} readOnly={readOnly} describedBy={note !== undefined ? noteId : undefined} invalid={error !== undefined} />;

  return (
    <div className={s.field}>
      <Label as="div">{label}</Label>
      <EditorBoundary fallback={plain}>
        <Suspense fallback={plain}>
          <MonacoJson label={label} value={value} onChange={onChange} schema={schema} onErrors={onErrors} lines={lines} readOnly={readOnly} />
        </Suspense>
      </EditorBoundary>
      {note !== undefined && <span id={noteId} className={error !== undefined ? s.error : s.hint} role={error !== undefined ? 'alert' : undefined}>{note}</span>}
    </div>
  );
}

/** The fallback: a textarea in the mono, syntax checked by JSON.parse. */
function PlainJson({ label, value, onChange, onErrors, lines, readOnly, describedBy, invalid }: {
  label: string; value: string; onChange: (t: string) => void; onErrors: (e: JsonError[]) => void; lines: number; readOnly?: boolean; describedBy?: string; invalid: boolean;
}) {
  useEffect(() => { onErrors(parseErrors(value)); }, [value, onErrors]);
  return (
    <textarea
      className={s.plain}
      aria-label={label}
      aria-describedby={describedBy}
      aria-invalid={invalid || undefined}
      rows={lines}
      spellCheck={false}
      readOnly={readOnly}
      value={value}
      onChange={(e) => onChange(e.target.value)}
    />
  );
}

/** Monaco failed to load (a chunk error, no workers): the plain editor stays. */
class EditorBoundary extends Component<{ fallback: ReactNode; children: ReactNode }, { failed: boolean }> {
  state = { failed: false };
  static getDerivedStateFromError() { return { failed: true }; }
  componentDidCatch(e: unknown) { console.warn('[kit] the JSON editor did not load; using the plain one', e); }
  render() { return this.state.failed ? this.props.fallback : this.props.children; }
}
