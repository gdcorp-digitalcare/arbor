// Package tsgen produces the TypeScript ambient declarations the operator
// UI's editor loads into Monaco so a bundle author gets completion and
// errors against the running node's SDK and host modules:
//
//   - the SDK's public types, emitted by tsc as .d.ts files into sdkdts/ and
//     embedded (sdk.go), served under node_modules/@arbor/sdk/ so an
//     `import ... from '@arbor/sdk'` resolves the way it does under tsc;
//   - one generated file, arbor.d.ts, declaring every `arbor:*` host module
//     the sandbox offers, rendered from the Go registry in HostModules so the
//     typing and the host stay in one place.
//
// The .d.ts rendering helpers follow the shape of the ambient_dts.go and
// schema.go generators in TLDR's tsgen package,
// ported here with the host modules Arbor has.
package tsgen

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// HostModule is one `arbor:<name>` module the sandbox resolves at import
// time: its specifier, a doc line, and the exports it offers.
type HostModule struct {
	Name    string // the full specifier, e.g. "arbor:crypto"
	Doc     string // one line; rendered as a JSDoc comment on the module
	Exports []Export
}

// Export is one member of a host module: a TypeScript declaration without
// the leading `export` (a function signature, `const x: T`, an interface, a
// type alias) and an optional doc line.
type Export struct {
	Decl string
	Doc  string
}

// HostModules is the registry of host modules with their typings, in the
// order they are rendered. A host module added to the sandbox is added here
// with the same signatures; the host-side tests pin the names.
func HostModules() []HostModule {
	return []HostModule{
		{
			Name: "arbor:crypto",
			Doc:  "Hashing and random identifiers inside the sandbox; every call is synchronous and pure.",
			Exports: []Export{
				{Decl: "type KeyHandle = { readonly __arborHandle: 'key' }", Doc: "An opaque key a host module minted; usable, never readable."},
				{Decl: "function sha256(data: string | Uint8Array): string", Doc: "Hex-encoded SHA-256 of data (a string is its UTF-8 bytes)."},
				{Decl: "function hmacSha256(key: string | Uint8Array | KeyHandle, data: string | Uint8Array): string", Doc: "Hex-encoded HMAC-SHA-256 of data under key."},
				{Decl: "function randomUUID(): string", Doc: "An identifier from the node's generator (a UUID in production)."},
			},
		},
		{
			Name: "arbor:prompt",
			Doc:  "The prompts the session pinned at creation; a synchronous lookup, never a fetch (docs/scripting.md \"Prompts\").",
			Exports: []Export{
				{Decl: "type PromptSource = 'store' | 'file'", Doc: "Where a prompt comes from; part of its key, with no fallback between sources."},
				{Decl: "function loadPrompt(id: string, opts?: { source?: PromptSource; ref?: string }): string", Doc: "The pinned text of the prompt declared as id: the shipped default, or what the configuration's prompt.<id> pinned in its place. A source names the declaration when an id is declared from two; throws when the session did not pin it (declare it with fromPrompt('<id>') or .prompts('<id>')). A ref must match the bundle's declaration."},
			},
		},
		{
			Name: "arbor:http",
			Doc:  "Recorded outbound HTTP to the endpoints the bundle declares (bundle({ http })), the import its grant (an environment may refuse it or narrow its hosts: the settings' capabilities): each call is recorded, and a resumed turn gets the recorded answer back without sending anything (docs/scripting.md \"Outbound HTTP\").",
			Exports: []Export{
				{Decl: "type Json = null | boolean | number | string | Json[] | { [key: string]: Json }", Doc: "A JSON value."},
				{Decl: "type Method = 'GET' | 'HEAD' | 'POST' | 'PUT' | 'PATCH' | 'DELETE' | 'OPTIONS'"},
				{Decl: "type QueryValue = string | number | boolean"},
				{Decl: "type HttpInit = { query?: Record<string, QueryValue | QueryValue[]>; headers?: Record<string, string>; json?: Json; body?: string | Uint8Array; timeout?: string | number; maxBytes?: number }",
					Doc: "A call's options: the query (sorted into the URL), headers (Host, Content-Length, Connection, Transfer-Encoding, Cookie and the endpoint's credential header are refused), json or body (one of; at most 1 MiB), a timeout (the endpoint's or 10s by default, at most the node's 60s), a lower response cap."},
				{Decl: "type HttpRequest = HttpInit & { endpoint: string; method?: Method; path?: string; url?: string }",
					Doc: "request()'s argument: the endpoint, the method (GET), and a path under the endpoint's URL or an absolute url on its origin or one of its declared hosts."},
				{Decl: "type HttpResponse = { ok: boolean; status: number; headers: Record<string, string>; contentType: string; bytes: number; text?: string; json?: Json; bodyRef?: string; exchange?: string; replayed: boolean }",
					Doc: "A call's answer, plain JSON: a non-2xx status is an answer (ok false), not an error. text for a textual body, json for a JSON one, bodyRef when the body is stored as an artifact (binary, or over 8 KiB); exchange is the recorded exchange's ref; replayed is true when it came from the record and nothing was sent."},
				{Decl: "type HttpError = Error & { code: string; reason: string; retryable: boolean; connection?: string; url?: string }",
					Doc: "A call that failed: req.invalid.http, not_found.http_endpoint, auth.forbidden.http_host, conflict.cap_refused, unavailable.http_credential, unavailable.http_timeout, unavailable.http_connect, conflict.http_response_too_large; for an endpoint whose auth names a connection, auth.forbidden.connection_principal (this actor acts for no holder of it) and, in a receive or a hook, unavailable.connection_needed with the connection and the authorize URL its holder opens (in a tool handler the call holds instead)."},
				{Decl: "type Endpoint = { readonly name: string; get(path?: string, init?: HttpInit): Promise<HttpResponse>; head(path?: string, init?: HttpInit): Promise<HttpResponse>; delete(path?: string, init?: HttpInit): Promise<HttpResponse>; options(path?: string, init?: HttpInit): Promise<HttpResponse>; post(path?: string, init?: HttpInit): Promise<HttpResponse>; put(path?: string, init?: HttpInit): Promise<HttpResponse>; patch(path?: string, init?: HttpInit): Promise<HttpResponse> }",
					Doc: "A declared endpoint: one function per method, each taking a path under the endpoint's URL."},
				{Decl: "function endpoint(name: string): Endpoint", Doc: "The endpoint the bundle declares as name; throws when it declares none (or the session did not pin it)."},
				{Decl: "function request(req: HttpRequest): Promise<HttpResponse>", Doc: "One call, described in full."},
				{Decl: "function isHttpError(e: unknown): e is HttpError", Doc: "Whether e is a call's failure (an HttpError)."},
			},
		},
		{
			Name: "arbor:node",
			Doc:  "Arbor's own API from actor code, called in process (docs/scripting.md \"The node's API\"). The import is not the grant: the environment states the policy (capabilities[\"arbor:node\"]: the scopes it acts with, the apps it acts on), or a session is refused. Each call is recorded, and a resumed turn gets the recorded answer back without calling again; an answer is the API's own body for the route.",
			Exports: []Export{
				{Decl: "type Json = null | boolean | number | string | Json[] | { [key: string]: Json }", Doc: "A JSON value."},
				{Decl: "type Answer = { [key: string]: Json }", Doc: "A route's answer, as the API returns it."},
				{Decl: "type NodeError = Error & { code: string; reason: string; retryable: boolean; details: { field?: string; code?: string; message: string }[] }",
					Doc: "A call that failed: auth.forbidden.capability (an app outside the policy, a structural change of the app itself, a capability write), auth.forbidden (a scope the policy does not give), conflict.cap_refused, and whatever the use case answers (not_found.session, req.invalid.settings, conflict.stale_version, ...)."},
				{Decl: "type SettingsKind = 'effective' | 'defaults' | 'environment' | 'overrides'"},
				{Decl: "type NodeApi = {\n" +
					"    stats(opts?: { app?: string; by?: 'app' | 'revision' | 'ingress'; window?: string }): Promise<Answer>;\n" +
					"    sessions: {\n" +
					"      find(opts?: { app?: string; status?: string; label?: Record<string, string>; partition?: string; limit?: number }): Promise<Answer>;\n" +
					"      get(id: string): Promise<Answer>;\n" +
					"      costs(id: string): Promise<Answer>;\n" +
					"      ledger(id: string, opts?: { after?: number; limit?: number }): Promise<Answer>;\n" +
					"      terminate(id: string): Promise<Answer>;\n" +
					"    };\n" +
					"    settings: {\n" +
					"      get(app?: string | null, kind?: SettingsKind): Promise<Answer>;\n" +
					"      put(app: string | null | undefined, patch: { [key: string]: Json }, opts?: { kind?: 'overrides' | 'environment'; publish?: boolean; note?: string }): Promise<Answer>;\n" +
					"    };\n" +
					"    prompts: {\n" +
					"      list(app?: string | null): Promise<Answer>;\n" +
					"      get(app: string | null | undefined, id: string): Promise<Answer>;\n" +
					"      put(app: string | null | undefined, id: string, text: string): Promise<Answer>;\n" +
					"      tag(app: string | null | undefined, id: string, tag: string, version: number): Promise<Answer>;\n" +
					"    };\n" +
					"    revisions: {\n" +
					"      publish(app?: string | null, opts?: { note?: string; release?: string }): Promise<Answer>;\n" +
					"      list(app?: string | null): Promise<Answer>;\n" +
					"    };\n" +
					"    releases: { list(app?: string | null): Promise<Answer> };\n" +
					"    labels: {\n" +
					"      set(app: string | null | undefined, label: string, revision: number): Promise<Answer>;\n" +
					"      list(app?: string | null): Promise<Answer>;\n" +
					"    };\n" +
					"    drafts: {\n" +
					"      get(app?: string | null): Promise<Answer>;\n" +
					"      stage(app: string | null | undefined, draft: { [key: string]: Json }): Promise<Answer>;\n" +
					"      review(app?: string | null): Promise<Answer>;\n" +
					"      publish(app?: string | null, opts?: { note?: string }): Promise<Answer>;\n" +
					"      discard(app?: string | null): Promise<Answer>;\n" +
					"    };\n" +
					"    apps: { list(): Promise<Answer> };\n" +
					"    nodes: { list(): Promise<Answer> };\n" +
					"    sheet(app?: string | null): Promise<Answer>;\n" +
					"  }",
					Doc: "The calls, each the route of the same name. Where a call takes an app, absent (or null) is the importing app. settings.put merges the patch into the document (RFC 7386: null removes a key; overrides by default) and publishes a revision from the current release unless publish is false."},
				{Decl: "const node: NodeApi", Doc: "The node's API, as the session's policy allows it."},
				{Decl: "function isNodeError(e: unknown): e is NodeError", Doc: "Whether e is a call's failure (a NodeError)."},
			},
		},
		{
			Name: "arbor:relay",
			Doc:  "A parent's answer to a call its child holds for it (docs/2026-12-19-design-child-holds.md): an approval addressed `to: { parent: true }`. The answerer is the actor whose code makes the call and the session its own, never an option; only the child's parent answers, only a hold addressed to it. Each call is a recorded host call. The import is the grant (capability.arbor:relay: false refuses it).",
			Exports: []Export{
				{Decl: "type Json = null | boolean | number | string | Json[] | { [key: string]: Json }", Doc: "A JSON value."},
				{Decl: "type RelayAnswer = { child: string; callId: string; approved: boolean; note?: string; decision?: string }",
					Doc: "child: the actor that holds the call; callId: its id; approved: true runs the call, false refuses it; note: the reason, kept on the answer; decision: the id of the message that carried the decision, whose speaker the answer is attributed to (read from the message, never named by the code; refused unless the message was posted to this actor by a participant of the session)."},
				{Decl: "type RelayHold = { call_id: string; tool: string; prompt?: string; arguments?: Json; expires_at: string }",
					Doc: "The call a child holds for its parent: what the parent is asked about. The child's `held` event carries none of it (it travels a stream); this recorded read does."},
				{Decl: "type RelayError = Error & { code: string; reason: string; retryable: boolean }",
					Doc: "A call that failed: auth.forbidden (not the child's parent, or the hold is addressed to someone else), conflict.no_pending_approval (it is not waiting, or already answered), not_found (no such actor)."},
				{Decl: "const relay: { answer(opts: RelayAnswer): Promise<{ answered: boolean }>; hold(opts: { child: string; callId: string }): Promise<RelayHold> }", Doc: "The relay."},
			},
		},
	}
}

// HostModuleNames lists the specifiers in HostModules, in order.
func HostModuleNames() []string {
	mods := HostModules()
	out := make([]string, len(mods))
	for i, m := range mods {
		out[i] = m.Name
	}
	return out
}

// RenderHostModules renders `declare module "<name>" { ... }` blocks for the
// given modules. Deterministic: the same registry gives byte-identical output.
func RenderHostModules(mods []HostModule) string {
	var b strings.Builder
	b.WriteString("// Arbor host modules: generated by script/tsgen from the node's registry. Do not edit.\n")
	b.WriteString("// Import them by specifier: import { sha256 } from 'arbor:crypto';\n")
	for _, m := range mods {
		b.WriteString("\n")
		if m.Doc != "" {
			fmt.Fprintf(&b, "/** %s */\n", m.Doc)
		}
		fmt.Fprintf(&b, "declare module %s {\n", tsString(m.Name))
		for _, e := range m.Exports {
			if e.Doc != "" {
				fmt.Fprintf(&b, "  /** %s */\n", e.Doc)
			}
			fmt.Fprintf(&b, "  export %s;\n", strings.TrimSuffix(strings.TrimSpace(e.Decl), ";"))
		}
		b.WriteString("}\n")
	}
	return b.String()
}

// HostModulesFile is the published path of the generated host-module
// declarations.
const HostModulesFile = "arbor.d.ts"

// SDKPrefix is where the SDK's declarations are published so Monaco's module
// resolution finds them for `import ... from '@arbor/sdk'`.
const SDKPrefix = "node_modules/@arbor/sdk/"

// Lib is everything the editor loads: published path -> declaration source,
// and a version that changes whenever any file does (an ETag).
type Lib struct {
	Files   map[string]string
	Version string
	// SDKEmbedded says the SDK declarations were present in the binary. When
	// false only the host modules are served (see sdkdts/README.md).
	SDKEmbedded bool
}

// Generate assembles the Lib from the embedded SDK declarations and the host
// module registry.
func Generate() Lib {
	files := map[string]string{HostModulesFile: RenderHostModules(HostModules())}
	sdk := SDKDeclarations()
	for p, src := range sdk {
		files[SDKPrefix+p] = src
	}
	return Lib{Files: files, Version: versionOf(files), SDKEmbedded: len(sdk) > 0}
}

// Declarations is the shape the HTTP edge consumes: the files and their
// version.
func (l Lib) Declarations() (map[string]string, string) { return l.Files, l.Version }

// versionOf hashes every file, in path order, to a short stable version.
func versionOf(files map[string]string) string {
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	h := sha256.New()
	for _, p := range paths {
		h.Write([]byte(p))
		h.Write([]byte{0})
		h.Write([]byte(files[p]))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// tsString renders s as a TypeScript string literal.
func tsString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
