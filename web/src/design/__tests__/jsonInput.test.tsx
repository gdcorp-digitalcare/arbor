// JsonInput as a form meets it: the label and the plain fallback while Monaco
// is not there, what is wrong reported through onValidate and the error slot;
// and the error mapping from Monaco's markers (Monaco itself is not tested).
import { describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen } from '@testing-library/react';
import { JsonInput } from '../JsonInput';
import { MARKER_ERROR, markersToErrors, parseErrors, summarize } from '../editor/jsonErrors';

vi.mock('../editor/MonacoJson', () => ({ default: () => { throw new Error('no Monaco in jsdom'); } }));

describe('JsonInput', () => {
  it('renders the label and the plain fallback, with the hint while the document is valid', () => {
    vi.spyOn(console, 'warn').mockImplementation(() => {});
    render(<JsonInput label="The answer" value={'{"ok": true}'} onChange={() => {}} hint="Checked against the result." />);
    expect(screen.getByText('The answer')).toBeTruthy();
    const box = screen.getByRole('textbox', { name: 'The answer' }) as HTMLTextAreaElement;
    expect(box.value).toBe('{"ok": true}');
    expect(screen.getByText('Checked against the result.')).toBeTruthy();
    expect(screen.queryByRole('alert')).toBeNull();
  });

  it('reports a syntax error through onValidate and in the error slot, and clears it', () => {
    vi.spyOn(console, 'warn').mockImplementation(() => {});
    const onValidate = vi.fn();
    function Host() {
      return <JsonInput label="Body" value={'{"a": '} onChange={() => {}} onValidate={onValidate} />;
    }
    const { rerender } = render(<Host />);
    expect(onValidate).toHaveBeenLastCalledWith([expect.objectContaining({ line: 1 })]);
    expect(screen.getByRole('alert').textContent).toMatch(/^Line 1:/);
    expect(screen.getByRole('textbox', { name: 'Body' }).getAttribute('aria-invalid')).toBe('true');
    rerender(<JsonInput label="Body" value={'{"a": 1}'} onChange={() => {}} onValidate={onValidate} />);
    expect(onValidate).toHaveBeenLastCalledWith([]);
    expect(screen.queryByRole('alert')).toBeNull();
  });

  it('hands every edit to onChange as text', () => {
    vi.spyOn(console, 'warn').mockImplementation(() => {});
    const onChange = vi.fn();
    render(<JsonInput label="Body" value="{}" onChange={onChange} />);
    fireEvent.change(screen.getByRole('textbox', { name: 'Body' }), { target: { value: '[1]' } });
    expect(onChange).toHaveBeenCalledWith('[1]');
  });
});

describe('the JSON error mapping', () => {
  it('Monaco markers: errors only (a schema violation, a syntax error), in reading order; warnings do not count', () => {
    const errors = markersToErrors([
      { severity: MARKER_ERROR, message: 'Missing property "status".', startLineNumber: 1, startColumn: 1 },
      { severity: 4, message: 'Trailing whitespace.', startLineNumber: 2, startColumn: 3 },
      { severity: MARKER_ERROR, message: 'Value is not accepted. Valid values: "placed", "shipped".', startLineNumber: 3, startColumn: 13 },
      { severity: MARKER_ERROR, message: 'Colon expected', startLineNumber: 1, startColumn: 1 - 0 + 8 },
    ]);
    expect(errors).toEqual([
      { line: 1, column: 1, message: 'Missing property "status".' },
      { line: 1, column: 9, message: 'Colon expected' },
      { line: 3, column: 13, message: 'Value is not accepted. Valid values: "placed", "shipped".' },
    ]);
  });

  it('the plain check: valid JSON has none; empty text and broken text have one, with its line', () => {
    expect(parseErrors('{"a": [1, 2]}')).toEqual([]);
    expect(parseErrors('  ')).toEqual([expect.objectContaining({ line: 1, message: expect.stringMatching(/Empty/) })]);
    const [e] = parseErrors('{\n  "a": 1,\n  "b" 2\n}');
    expect(e!.line).toBe(3);
    expect(parseErrors('{"a": }')).toHaveLength(1);
  });

  it('the error slot reads the first error and counts the rest', () => {
    expect(summarize([])).toBeUndefined();
    expect(summarize([{ line: 2, column: 1, message: 'Missing property "status".' }, { line: 4, column: 3, message: 'x' }]))
      .toBe('Line 2: Missing property "status". (and 1 more)');
  });
});
