// What the Settings pages' plane sections share: a section's head, the verb
// asked inline before it runs (a revoke, a delete), a write's refusal in
// words, and the cache refresh after a write.
import { useState, type ReactNode } from 'react';
import { useQueryClient } from '@tanstack/react-query';
import { Button, Text, Title } from '../..';
import { useSource } from '../../data/source';
import s from './Plane.module.css';

/** A section: its title, its count, a note beside them, its body. */
export function PlaneSection({ id, title, count, note, children }: { id: string; title: string; count?: ReactNode; note?: ReactNode; children: ReactNode }) {
  return (
    <section className={s.section} id={id} aria-labelledby={`${id}-title`}>
      <div className={s.head}>
        <Title level="section" id={`${id}-title`}>{title}</Title>
        {count !== undefined && <Text size="sm" tone="tertiary" tnum>{count}</Text>}
        {note}
      </div>
      {children}
    </section>
  );
}

/** A write's refusal in words: the envelope's reason, else the error's message. */
export function refusalOf(e: unknown): string {
  if (e && typeof e === 'object' && 'reason' in e && typeof (e as { reason: unknown }).reason === 'string') return (e as { reason: string }).reason;
  return e instanceof Error ? e.message : String(e);
}

/**
 * A verb asked first: the button, then in its place the question with the verb
 * again and Keep. `run` is the write; its refusal shows under the row.
 */
export function Confirmed({ label, question, verb, run, icon, onError }: {
  label: string; question: string; verb: string; run: () => Promise<unknown>; icon?: Parameters<typeof Button>[0]['icon']; onError: (why: string | undefined) => void;
}) {
  const [asking, setAsking] = useState(false);
  const [busy, setBusy] = useState(false);
  if (!asking) return <Button size="sm" variant="tertiary" danger icon={icon} onClick={() => { onError(undefined); setAsking(true); }}>{label}</Button>;
  return (
    <span className={s.confirm} role="group" aria-label={question}>
      <Text size="xs" tone="secondary">{question}</Text>
      <Button size="sm" danger disabled={busy} onClick={() => {
        setBusy(true);
        run().then(() => setAsking(false), (e: unknown) => onError(refusalOf(e))).finally(() => setBusy(false));
      }}>{verb}</Button>
      <Button size="sm" variant="tertiary" onClick={() => setAsking(false)}>Keep</Button>
    </span>
  );
}

/** The refresh after a write: the view's cache for the current source, by its key. */
export function useRefresh(key: readonly unknown[]): () => Promise<void> {
  const qc = useQueryClient();
  const [source] = useSource();
  return () => qc.invalidateQueries({ queryKey: ['design.view', source, ...key] });
}
