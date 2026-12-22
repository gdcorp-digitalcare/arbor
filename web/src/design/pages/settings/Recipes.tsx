/*
 * The environment's provider recipes, beside the providers on its Settings
 * (docs/console-handoff.md "Connections, N2" and "N3"; docs/connections-
 * design.md §3): how each provider authorizes. A ruled list, a row a recipe:
 * its name and kind, ready or a shipped template to complete (or incomplete),
 * the scopes it offers as a code list (never a row of badges), its client (the client id an admin registered
 * at the provider, or what the node's registration found for an mcp
 * recipe; or none), when it was last put and by whom.
 *
 * Above the list, prominent, the callback URL to register at each outside
 * service (the node's public URL and the connections module's path), with its
 * copy and a sentence saying it is this environment's own. The node's views name no public
 * URL, so on the API source the line shows the path and says the node's
 * public URL goes before it.
 *
 * Verbs: Edit on the row and Add above it open the recipe's drawer form
 * (?peek=recipe:<name>, ?peek=recipe:new): the fields a put takes, the client
 * secret a reference (`secret:<name>` or `${NAME}`) shown as written and
 * never read back, a literal refused before the put. Delete on the row, asked
 * first. Register beside an mcp recipe the node has not registered with yet:
 * a client id when one was registered by hand, else the node discovers and
 * registers; a refusal (503 unavailable.connection_recipe) shows its reason.
 */
import { useState, type FormEvent } from 'react';
import {
  Button, CodeList, Drawer, DrawerBody, DrawerFoot, DrawerForm, DrawerHead, DrawerSection, Field, Label, Segmented, Status, Tag, Text, TextInput, Time, Tooltip, type StatusTone,
} from '../..';
import { Copy, Plus, Trash } from '../../icons';
import { useQueryState } from '../../console/query';
import { useView } from '../../data/useView';
import { useSource } from '../../data/source';
import { planeWrites, recipesLoaders } from '../../data/plane';
import { isSecretReference, mayRegister, recipeState, type Recipe, type RecipePut, type RecipesView } from '../../data/planeViews';
import { ViewFailed } from '../../console/ViewState';
import { Confirmed, PlaneSection, refusalOf, useRefresh } from './common';
import s from './Plane.module.css';

const KEY = ['plane.recipes'] as const;
const PEEK = 'peek';
const PEEK_RECIPE = 'recipe:';
const NEW = 'new';

export function EnvRecipes({ asOf }: { asOf: string }) {
  const q = useView(KEY, recipesLoaders);
  return (
    <PlaneSection id="settings-recipes" title="Connection recipes" count={q.data ? `${q.data.recipes.length} ${q.data.recipes.length === 1 ? 'recipe' : 'recipes'}` : undefined} note={<Text size="sm" tone="tertiary">how each outside service authorizes a connection</Text>}>
      {q.isPending ? <Text size="sm" tone="tertiary">reading the recipes…</Text> : q.isError ? <ViewFailed what="The recipes" error={q.error} source={q.source} /> : <RecipesBody view={q.data} asOf={asOf} />}
    </PlaneSection>
  );
}

const STATE: Record<ReturnType<typeof recipeState>, { tone: StatusTone; word: string }> = {
  ready: { tone: 'ok', word: 'Ready' },
  'shipped template': { tone: 'warn', word: 'Shipped template' },
  incomplete: { tone: 'warn', word: 'Incomplete' },
};

/** The callback line: the URL the node serves, or the path with what goes before it. */
export function callbackLine(c: RecipesView['callback']): { line: string; note?: string } {
  if (c.url) return { line: c.url };
  return { line: c.path, note: "this node was started without a public URL, so only the path is known: put the node's public address (its --public-url) before it. A node started without one cannot finish a sign-in." };
}

export function RecipesBody({ view, asOf }: { view: RecipesView; asOf: string }) {
  const q = useQueryState();
  const peek = q.get(PEEK) ?? '';
  const editing = peek.startsWith(PEEK_RECIPE) ? peek.slice(PEEK_RECIPE.length) : undefined;
  const recipe = editing && editing !== NEW ? view.recipes.find((r) => r.name === editing) : undefined;
  const cb = callbackLine(view.callback);
  const clipboard = typeof navigator !== 'undefined' ? navigator.clipboard : undefined;
  return (
    <>
      <div className={s.callback} role="group" aria-label="Callback URL">
        <Label>Callback URL</Label>
        <span className={s.callbackLine}>
          <span className={s.callbackText}><Text size="sm" mono weight="medium">{cb.line}</Text></span>
          {clipboard && <Button size="sm" variant="secondary" icon={Copy} onClick={() => { void clipboard.writeText(cb.line).catch(() => {}); }}>Copy</Button>}
        </span>
        <Text size="sm" tone="secondary">This is this environment's own callback address. Register it at each outside service (in its OAuth app's settings, as the redirect or callback URL) before anyone connects: the service sends people back here after they sign in.</Text>
        {cb.note && <Text size="xs" tone="warn">{cb.note}</Text>}
      </div>
      {view.recipes.length === 0
        ? <Text as="p" size="sm" tone="tertiary">No recipe: no connection can be authorized.</Text>
        : (
          <ul className={s.list} aria-label="Recipes">
            {view.recipes.map((r) => <RecipeRow key={r.name} r={r} asOf={asOf} onEdit={() => q.set({ [PEEK]: `${PEEK_RECIPE}${r.name}` })} />)}
          </ul>
        )}
      <span><Button size="sm" icon={Plus} onClick={() => q.set({ [PEEK]: `${PEEK_RECIPE}${NEW}` })}>Add a recipe</Button></span>
      <Drawer open={editing !== undefined} onClose={() => q.close(PEEK)}>
        <DrawerHead kind="Recipe" title={editing === NEW ? 'A new recipe' : `Edit ${editing ?? ''}`} />
        {editing !== undefined && (editing === NEW || recipe
          ? <RecipeForm key={editing} recipe={recipe} onDone={() => q.close(PEEK)} />
          : <DrawerBody><Text tone="tertiary">There is no recipe {editing}.</Text></DrawerBody>)}
      </Drawer>
    </>
  );
}

function RecipeRow({ r, asOf, onEdit }: { r: Recipe; asOf: string; onEdit: () => void }) {
  const [source] = useSource();
  const refresh = useRefresh(KEY);
  const [error, setError] = useState<string>();
  const [registering, setRegistering] = useState(false);
  const [clientId, setClientId] = useState('');
  const [busy, setBusy] = useState(false);
  const st = STATE[recipeState(r)];
  const register = async (e: FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setError(undefined);
    try {
      await planeWrites[source].registerRecipe(r.name, clientId.trim() || undefined);
      setRegistering(false);
      await refresh();
    } catch (err) {
      setError(refusalOf(err));
    } finally {
      setBusy(false);
    }
  };
  return (
    <li className={s.row} data-recipe={r.name}>
      <span className={s.main}>
        <span className={s.nameLine}><Text weight="medium" mono>{r.name}</Text><Tag mono>{r.kind}</Tag><Status tone={st.tone} size="sm">{st.word}</Status></span>
        {r.note && <Text size="xs" tone="tertiary">{r.note}</Text>}
      </span>
      <span className={s.mid}>
        {r.scopes.length > 0 ? <CodeList items={r.scopes} label="Scopes" size="xs" /> : <Text size="xs" tone="tertiary">{r.kind === 'mcp' ? 'the server says' : 'any scope'}</Text>}
        {r.url && <Text size="xs" tone="tertiary" mono>{r.url}</Text>}
      </span>
      <span className={s.end}>
        {r.client
          ? <Text size="xs" tone="secondary">registered <Text size="xs" tone="secondary" mono>{r.client.clientId}</Text>{r.client.registeredAt && <> <Time form="relative" at={r.client.registeredAt} now={asOf} size="xs" /></>}</Text>
          : r.clientId
            ? <Text size="xs" tone="secondary">client <Text size="xs" tone="secondary" mono>{r.clientId}</Text></Text>
            : <Text size="xs" tone="tertiary">no client</Text>}
        {r.clientSecret && (
          <Tooltip label="a reference the node resolves at the exchange; the recipe holds no secret">
            <span tabIndex={0}><Text size="xs" tone="tertiary" mono>{r.clientSecret}</Text></span>
          </Tooltip>
        )}
        {r.updatedAt
          ? <Text size="xs" tone="tertiary">put <Time form="relative" at={r.updatedAt} now={asOf} size="xs" />{r.updatedBy ? ` by ${r.updatedBy}` : ''}</Text>
          : r.shipped ? <Text size="xs" tone="tertiary">as shipped</Text> : null}
      </span>
      <span className={s.verbs}>
        {registering ? (
          <form className={s.confirm} aria-label={`Register ${r.name}`} onSubmit={(e) => { void register(e); }}>
            <TextInput size="sm" mono aria-label="Client id registered by hand (optional)" placeholder="client id, or discover" value={clientId} onChange={(e) => setClientId(e.target.value)} />
            <Button size="sm" type="submit" disabled={busy}>Register</Button>
            <Button size="sm" variant="tertiary" onClick={() => setRegistering(false)}>Cancel</Button>
          </form>
        ) : (
          <>
            {mayRegister(r) && <Button size="sm" onClick={() => { setError(undefined); setRegistering(true); }}>Register</Button>}
            <Button size="sm" variant="tertiary" onClick={onEdit}>Edit…</Button>
            <Confirmed label="Delete" icon={Trash} question={`Delete ${r.name}? A connection on it cannot be authorized until it is put again.`} verb="Delete" onError={setError}
              run={async () => { await planeWrites[source].deleteRecipe(r.name); await refresh(); }} />
          </>
        )}
      </span>
      {error && <span className={s.error} role="alert"><Text size="xs" tone="bad">{error}</Text></span>}
    </li>
  );
}

/** Space- or comma-separated words as a list. */
const words = (v: string) => v.split(/[\s,]+/).map((x) => x.trim()).filter(Boolean);

/** `k=v k2=v2` as a map, and back. */
export function paramsOf(v: string): Record<string, string> {
  const out: Record<string, string> = {};
  for (const w of words(v)) {
    const i = w.indexOf('=');
    if (i > 0) out[w.slice(0, i)] = w.slice(i + 1);
  }
  return out;
}
const paramsLine = (p?: Record<string, string>) => Object.entries(p ?? {}).map(([k, v]) => `${k}=${v}`).join(' ');

/** Why a recipe cannot be put yet, by field; none: it can. A literal client secret is refused here, before the node refuses it. */
export function recipeRefusals(name: string, p: RecipePut): Record<string, string> {
  const out: Record<string, string> = {};
  if (!/^[a-z][a-z0-9_-]{0,31}$/.test(name)) out['name'] = 'lowercase letters, digits, _ and -, starting with a letter';
  if (p.clientSecret && !isSecretReference(p.clientSecret)) out['clientSecret'] = 'a reference, never the secret: secret:<name> or ${NAME}';
  if (p.kind === 'mcp' && !p.url) out['url'] = "an mcp recipe names its server's URL";
  return out;
}

function RecipeForm({ recipe, onDone }: { recipe?: Recipe; onDone: () => void }) {
  const [source] = useSource();
  const refresh = useRefresh(KEY);
  const [name, setName] = useState(recipe?.name ?? '');
  const [kind, setKind] = useState<string>(recipe?.kind ?? 'oauth2');
  const [authorizeUrl, setAuthorizeUrl] = useState(recipe?.authorizeUrl ?? '');
  const [tokenUrl, setTokenUrl] = useState(recipe?.tokenUrl ?? '');
  const [revokeUrl, setRevokeUrl] = useState(recipe?.revokeUrl ?? '');
  const [clientId, setClientId] = useState(recipe?.clientId ?? '');
  const [clientSecret, setClientSecret] = useState(recipe?.clientSecret ?? '');
  const [scopes, setScopes] = useState((recipe?.scopes ?? []).join(' '));
  const [pkce, setPkce] = useState(recipe?.pkce ?? true);
  const [tokenAuth, setTokenAuth] = useState(recipe?.tokenAuth ?? 'basic');
  const [params, setParams] = useState(paramsLine(recipe?.authorizeParams));
  const [url, setUrl] = useState(recipe?.url ?? '');
  const [note, setNote] = useState(recipe?.note ?? '');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string>();
  const put: RecipePut = kind === 'mcp'
    ? { kind, url: url.trim(), scopes: words(scopes), ...(note ? { note } : {}) }
    : {
      kind, authorizeUrl: authorizeUrl.trim(), tokenUrl: tokenUrl.trim(), ...(revokeUrl.trim() ? { revokeUrl: revokeUrl.trim() } : {}),
      ...(clientId.trim() ? { clientId: clientId.trim() } : {}), ...(clientSecret.trim() ? { clientSecret: clientSecret.trim() } : {}),
      scopes: words(scopes), pkce, tokenAuth, authorizeParams: paramsOf(params), ...(note ? { note } : {}),
    };
  const refusals = recipeRefusals(name, put);
  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (Object.keys(refusals).length > 0) return;
    setBusy(true);
    setError(undefined);
    try {
      await planeWrites[source].putRecipe(name, put);
      await refresh();
      onDone();
    } catch (err) {
      setError(refusalOf(err));
    } finally {
      setBusy(false);
    }
  };
  return (
    <DrawerForm label="Recipe" onSubmit={(e) => { void submit(e); }}>
      <DrawerBody>
        <DrawerSection>
          <div className={s.fields}>
            {!recipe && <Field label="Name" error={name && refusals['name'] ? refusals['name'] : undefined}><TextInput mono value={name} onChange={(e) => setName(e.target.value)} placeholder="github" /></Field>}
            <Segmented label="Kind" value={kind} onChange={setKind} options={[{ value: 'oauth2', label: 'OAuth 2.0' }, { value: 'mcp', label: 'MCP server' }]} />
            {kind === 'mcp' ? (
              <Field label="Server URL" error={refusals['url']}><TextInput mono value={url} onChange={(e) => setUrl(e.target.value)} placeholder="https://mcp.example/v1/mcp" /></Field>
            ) : (
              <>
                <Field label="Authorize URL"><TextInput mono value={authorizeUrl} onChange={(e) => setAuthorizeUrl(e.target.value)} /></Field>
                <Field label="Token URL"><TextInput mono value={tokenUrl} onChange={(e) => setTokenUrl(e.target.value)} /></Field>
                <Field label="Revoke URL" hint="optional: where a token is revoked (RFC 7009)"><TextInput mono value={revokeUrl} onChange={(e) => setRevokeUrl(e.target.value)} /></Field>
                <Field label="Client id" hint="the client registered at the provider"><TextInput mono value={clientId} onChange={(e) => setClientId(e.target.value)} /></Field>
                <Field label="Client secret" hint="a reference the node resolves, shown as written: secret:<name> or ${NAME}" error={refusals['clientSecret']}>
                  <TextInput mono value={clientSecret} onChange={(e) => setClientSecret(e.target.value)} placeholder="secret:github-client" />
                </Field>
                <Text size="xs" tone="tertiary">How the client authenticates at the token endpoint</Text>
                <Segmented label="Token endpoint authentication" value={tokenAuth} onChange={setTokenAuth} options={[{ value: 'basic', label: 'HTTP Basic' }, { value: 'post', label: 'In the body' }]} />
                <label className={s.check}><input type="checkbox" checked={pkce} onChange={(e) => setPkce(e.target.checked)} /><Text size="sm">Send a PKCE challenge</Text></label>
                <Field label="Authorize parameters" hint="further parameters the authorize URL needs, as key=value"><TextInput mono value={params} onChange={(e) => setParams(e.target.value)} placeholder="audience=api.example.com prompt=consent" /></Field>
              </>
            )}
            <Field label="Scopes" hint="what the provider offers, space-separated; empty: any"><TextInput mono value={scopes} onChange={(e) => setScopes(e.target.value)} /></Field>
            <Field label="Note"><TextInput value={note} onChange={(e) => setNote(e.target.value)} /></Field>
          </div>
        </DrawerSection>
        {error && <DrawerSection><span role="alert"><Text size="sm" tone="bad">{error}</Text></span></DrawerSection>}
      </DrawerBody>
      <DrawerFoot label="Recipe actions" note={recipe?.shipped ? 'A put replaces the shipped template; the node will not load it over yours.' : undefined}>
        <Button type="submit" variant="primary" disabled={busy || Object.keys(refusals).length > 0}>Put the recipe</Button>
      </DrawerFoot>
    </DrawerForm>
  );
}
