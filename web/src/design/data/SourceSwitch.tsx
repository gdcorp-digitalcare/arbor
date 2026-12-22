// The source switch for the shell's bar: Mock · API. A developer's control, so
// it shows only in development or when the link names a source (?source=).
import { useSearch } from 'wouter';
import { Segmented } from '../Field';
import { showsSwitch, useSource, type Source } from './source';

const OPTIONS = [
  { value: 'mock', label: 'Mock' },
  { value: 'api', label: 'API' },
];

export function SourceSwitch() {
  const search = useSearch();
  const [source, setSource] = useSource();
  if (!showsSwitch(search)) return null;
  return <Segmented size="sm" label="Data source" options={OPTIONS} value={source} onChange={(v) => setSource(v as Source)} />;
}
