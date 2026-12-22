/*
 * The secret plane at a scope, on the environment's Settings (the `env` scope)
 * and on an app's (`app/<app>` and every scope under it: a partition's, a
 * participant's): docs/console-handoff.md "The configuration model's C3".
 *
 * A ruled list of records, a row a secret: its name and scope, its version,
 * who created it and when, its last rotation, and the previous version while
 * it is still readable. No value is ever on the wire, so nothing here reveals
 * or copies one. Verbs, all the admin's: Rotate on the row (a password field in
 * the row's place, cleared after), Delete on the row (asked first), and a
 * light form under the list to put one (create or replace): its name (the
 * plane's pattern), its scope (the section's, or one under it), its value in a
 * password field cleared after the put. A configuration names one as
 * `secret:<name>`.
 */
import { useState, type FormEvent } from 'react';
import { Button, Field, Tag, Text, TextInput, Time } from '../..';
import { Icon, Plus, Rotate, Secret, Trash } from '../../icons';
import { useView } from '../../data/useView';
import { useSource } from '../../data/source';
import { planeWrites, secretsLoaders } from '../../data/plane';
import { SECRET_NAME, type SecretRecord, type SecretsView } from '../../data/planeViews';
// a section's own read: its pending state is a quiet line, not the page's loading status (the page has one)
import { ViewFailed } from '../../console/ViewState';
import { Confirmed, PlaneSection, refusalOf, useRefresh } from './common';
import s from './Plane.module.css';

const KEY = (scope: string, under: boolean) => ['plane.secrets', scope, under] as const;

/** The secrets at `scope` (and, `under`, every scope below it). `id` is the section's anchor. */
export function SecretsSection({ scope, under, asOf, id = 'settings-secrets', lead }: { scope: string; under: boolean; asOf: string; id?: string; lead?: string }) {
  const q = useView(KEY(scope, under), secretsLoaders(scope, under));
  return (
    <PlaneSection id={id} title="Secrets" count={q.data ? `${q.data.secrets.length} ${q.data.secrets.length === 1 ? 'secret' : 'secrets'}` : undefined} note={<Text size="sm" tone="tertiary">{under ? `at ${scope} and under it` : `at ${scope}`} · values are never shown</Text>}>
      {lead && <Text as="p" size="sm" tone="secondary">{lead}</Text>}
      {q.isPending ? <Text size="sm" tone="tertiary">reading the secrets…</Text> : q.isError ? <ViewFailed what="The secrets" error={q.error} source={q.source} /> : <SecretsBody view={q.data} asOf={asOf} />}
    </PlaneSection>
  );
}

export function SecretsBody({ view, asOf }: { view: SecretsView; asOf: string }) {
  return (
    <>
      {view.secrets.length === 0
        ? <Text as="p" size="sm" tone="tertiary">No secret is kept {view.under ? `at ${view.scope} or under it` : `at ${view.scope}`}.</Text>
        : (
          <ul className={s.list} aria-label="Secrets">
            {view.secrets.map((r) => <SecretRow key={`${r.scope}/${r.name}`} view={view} r={r} asOf={asOf} />)}
          </ul>
        )}
      <PutForm view={view} />
    </>
  );
}

function SecretRow({ view, r, asOf }: { view: SecretsView; r: SecretRecord; asOf: string }) {
  const [source] = useSource();
  const refresh = useRefresh(KEY(view.scope, view.under));
  const [error, setError] = useState<string>();
  const [rotating, setRotating] = useState(false);
  const [value, setValue] = useState('');
  const [busy, setBusy] = useState(false);
  const below = r.scope !== view.scope;
  const rotate = async (e: FormEvent) => {
    e.preventDefault();
    if (!value) return;
    setBusy(true);
    setError(undefined);
    try {
      await planeWrites[source].rotateSecret(r.scope, r.name, value);
      setRotating(false);
      await refresh();
    } catch (err) {
      setError(refusalOf(err));
    } finally {
      // the value never outlives its write
      setValue('');
      setBusy(false);
    }
  };
  const previousLive = r.previousVersion !== undefined && r.previousUntil !== undefined && Date.parse(r.previousUntil) > Date.parse(asOf);
  return (
    <li className={s.row} data-secret={`${r.scope}/${r.name}`}>
      <span className={s.main}>
        <span className={s.nameLine}><Icon icon={Secret} size="xs" /><Text weight="medium" mono>{r.name}</Text></span>
        {below ? <Tag mono name="scope">{r.scope}</Tag> : <Text size="xs" tone="tertiary" mono>secret:{r.name}</Text>}
      </span>
      <span className={s.mid}>
        <Text size="sm" tone="secondary" tnum>version {r.version}</Text>
        {previousLive && <Text size="xs" tone="warn">version {r.previousVersion} readable until <Time form="relative" at={r.previousUntil!} now={asOf} size="xs" /></Text>}
      </span>
      <span className={s.end}>
        <Text size="xs" tone="tertiary">created <Time form="relative" at={r.createdAt} now={asOf} size="xs" />{r.createdBy ? ` by ${r.createdBy}` : ''}</Text>
        {r.rotatedAt && <Text size="xs" tone="tertiary">rotated <Time form="relative" at={r.rotatedAt} now={asOf} size="xs" />{r.rotatedBy ? ` by ${r.rotatedBy}` : ''}</Text>}
      </span>
      <span className={s.verbs}>
        {rotating ? (
          <form className={s.confirm} aria-label={`Rotate ${r.name}`} onSubmit={(e) => { void rotate(e); }}>
            <TextInput size="sm" type="password" autoComplete="new-password" aria-label={`The new value of ${r.name}`} placeholder="the new value" value={value} onChange={(e) => setValue(e.target.value)} />
            <Button size="sm" type="submit" disabled={!value || busy}>Rotate</Button>
            <Button size="sm" variant="tertiary" onClick={() => { setValue(''); setRotating(false); }}>Cancel</Button>
          </form>
        ) : (
          <>
            <Button size="sm" icon={Rotate} onClick={() => { setError(undefined); setRotating(true); }}>Rotate</Button>
            <Confirmed label="Delete" icon={Trash} question={`Delete ${r.name}? A configuration naming it stops resolving.`} verb="Delete" onError={setError}
              run={async () => { await planeWrites[source].deleteSecret(r.scope, r.name); await refresh(); }} />
          </>
        )}
      </span>
      {error && <span className={s.error} role="alert"><Text size="xs" tone="bad">{error}</Text></span>}
    </li>
  );
}

/** Why a put cannot go yet, in words; none: it can. */
export function putRefusal(scope: string, base: string, under: boolean, name: string, value: string): string | undefined {
  if (!name) return 'name it';
  if (!SECRET_NAME.test(name)) return 'a name is letters, digits, _ . and -, starting with a letter, a digit or _ (at most 128)';
  if (scope !== base && !(under && scope.startsWith(`${base}/`))) return under ? `the scope is ${base} or one under it` : `the scope is ${base}`;
  if (!value) return 'give its value';
  return undefined;
}

function PutForm({ view }: { view: SecretsView }) {
  const [source] = useSource();
  const refresh = useRefresh(KEY(view.scope, view.under));
  const [name, setName] = useState('');
  const [scope, setScope] = useState(view.scope);
  const [value, setValue] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string>();
  const [done, setDone] = useState<string>();
  const why = putRefusal(scope, view.scope, view.under, name, value);
  const badName = name !== '' && !SECRET_NAME.test(name);
  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (why) return;
    setBusy(true);
    setError(undefined);
    setDone(undefined);
    try {
      const r = await planeWrites[source].putSecret(scope, name, value);
      setDone(`${r.name} is version ${r.version} at ${r.scope}`);
      setName('');
      await refresh();
    } catch (err) {
      setError(refusalOf(err));
    } finally {
      // cleared whatever the answer: the value is never kept in the page
      setValue('');
      setBusy(false);
    }
  };
  return (
    <form className={s.form} aria-label="Put a secret" onSubmit={(e) => { void submit(e); }}>
      <span className={s.field}>
        <Field label="Name" error={badName ? 'letters, digits, _ . and -' : undefined}>
          <TextInput size="sm" mono value={name} onChange={(e) => setName(e.target.value)} placeholder="carrier-api-key" />
        </Field>
      </span>
      {view.under && (
        <span className={s.field}>
          <Field label="Scope">
            <TextInput size="sm" mono value={scope} onChange={(e) => setScope(e.target.value)} />
          </Field>
        </span>
      )}
      <span className={s.field}>
        <Field label="Value">
          <TextInput size="sm" type="password" autoComplete="new-password" value={value} onChange={(e) => setValue(e.target.value)} placeholder="never shown again" />
        </Field>
      </span>
      <span className={s.formVerbs}>
        <Button size="sm" type="submit" icon={Plus} disabled={!!why || busy}>Put</Button>
        {why && name !== '' && <Text size="xs" tone="tertiary">{why}</Text>}
        {done && <span role="status"><Text size="xs" tone="secondary">{done}</Text></span>}
      </span>
      {error && <span className={s.error} role="alert"><Text size="xs" tone="bad">{error}</Text></span>}
    </form>
  );
}
