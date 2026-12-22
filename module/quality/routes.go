package quality

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
)

// Routes (docs/2026-10-04-design-resource.md §7), mounted under
// /v1/apps/{app}/m/quality, operator routes all (domain.ModuleNeedsOperator:
// the app scope, no declaration, no participant), collections by entity. A
// listing answers {items: [...]} (a paged one ?limit=&after= and next); a
// create 201 with the entity; a delete 204. A case has one owner, an
// experiment or a benchmark; a run is reached under its owner.
//
//	GET    /evals                                    quality.read   the latest version of each
//	GET    /evals/{eval}                             quality.read   ?version= (default the latest)
//	PUT    /evals/{eval}                             quality.write  {note?, matcher, checks?, judge?, rule?}: a new version (none when nothing changed)
//	DELETE /evals/{eval}                             quality.write  every version, and its grades
//	POST   /grades                                   quality.run    {eval, session}: the session graded now, {items: grades}
//	GET    /grades                                   quality.read   ?eval (required), version, session, run, live, since, until, limit, after; by=revision|arm|source, bucket=24h: {items, next?, aggregate}
//	GET    /cases                                    quality.read   ?experiment=, ?benchmark=; paged
//	POST   /cases                                    quality.write  a case of an owner {experiment | benchmark}; origin {session, at} captures its prefix; slice? the original's
//	GET    /cases/{id}                               quality.read
//	PUT    /cases/{id}                               quality.write  refused: a case is immutable (conflict.quality_case_immutable)
//	DELETE /cases/{id}                               quality.write  its prefix file with the last case holding it
//	POST   /cases/{id}/keep                          quality.write  {experiment | benchmark}: a copy kept into another owner
//	GET    /prefixes/{digest}                        quality.read   the prefix file (an archive file)
//	GET    /benchmarks                               quality.read   paged
//	GET    /benchmarks/{name}                        quality.read
//	PUT    /benchmarks/{name}                        quality.write  {note?, every_revision?, bands?: {good, acceptable}}
//	DELETE /benchmarks/{name}                        quality.write  with its cases (its runs stay)
//	GET    /benchmarks/{name}/cases                  quality.read
//	PUT    /benchmarks/{name}/cases/{case}           quality.write  {holdout?, regression?}: one case's marks
//	DELETE /benchmarks/{name}/cases/{case}           quality.write  a case of the benchmark's, deleted
//	POST   /benchmarks/{name}/runs                   quality.run    {revisions?: [n, ...] (an arm each; none: the latest's alone), label?, policy?, space?}: 202
//	GET    /benchmarks/{name}/runs                   quality.read   paged
//	GET    /experiments                              quality.read   ?status, paged: the experiments
//	POST   /experiments                              quality.write  {question, base?, evals?, objective?, gather?, holdout?: {share, seed}, cases?, candidates?}
//	GET    /experiments/{id}                         quality.read
//	DELETE /experiments/{id}                         quality.write  with its cases and its runs
//	GET    /experiments/{id}/cases                   quality.read   each tuning or held out
//	PUT    /experiments/{id}/cases/{case}            quality.write  {holdout}: one case flipped
//	GET    /experiments/{id}/candidates              quality.read   ?all=true shows the dropped; each its runs
//	POST   /experiments/{id}/candidates              quality.write  {overlay, note?}: the next cN
//	POST   /experiments/{id}/candidates/{c}/drop     quality.write
//	POST   /experiments/{id}/candidates/{c}/restore  quality.write
//	PUT    /experiments/{id}/gather                  quality.write  {eval, window?, revision?, ingress?, labels?, open?, limit?}
//	POST   /experiments/{id}/runs                    quality.run    {candidates?, label?, policy?, space?}: 202
//	GET    /experiments/{id}/runs                    quality.read   paged
//	POST   /experiments/{id}/holdout                 quality.run    {candidates?, label?, policy?}: 202, the holdout run
//	POST   /experiments/{id}/conclude                quality.write  and settings:write (the draft's): {promote | abandon, from?, note?}
//	GET    …/runs/{run}                              quality.read   under its benchmark or its experiment
//	GET    …/runs/{run}/replays                      quality.read
//	POST   …/runs/{run}/cancel                       quality.run
//	DELETE …/runs/{run}                              quality.run    204: an ended run's kept replays purged (the run and its records stay)
//	GET    /view/experiments                         quality.read   ?status, paged: the listing's rows (question, base, current, dropped, cases, latest verdict, confirmed, cost)
//	GET    /view/experiments/{id}                    quality.read   the summary: the latest grid, the holdout block, the run history with rulers, lineage, candidates, new matches
//	GET    /view/experiments/{id}/candidates         quality.read   paged: each its keys, runs, best delta, status
//	GET    /view/experiments/{id}/cases              quality.read   paged: the cases, and the gather's new matches with its last run
//	GET    /view/benchmarks                          quality.read   ?revisions=N (10, at most 50): the heat map, the serving revision marked, the newest's profile
//	GET    /view/benchmarks/{name}                   quality.read   the note, the bands, the cases, the history by revision, the runs
//	GET    /view/runs/{run}                          quality.read   the head, the grid of cases × arms, the footer by owner
//	GET    /view/runs/{run}/{case}/{arm}             quality.read   the cell: transcripts, first divergence, grades with checks, the step diff
//	GET    /view/probes                              quality.read   paged: who, when, where, the change, cost, what was kept
//	GET    /view                                     quality.read   ?window: the hub: the quality events, the component counts, spend by component with the prior span
//	GET    /view/evals                               quality.read   ?window: evals × live revisions, {mean, n} from monitors, threshold, readable n, tier; the evals no monitor runs
//	GET    /view/evals/{eval}                        quality.read   ?window, limit, after: the structure, the trend per live revision per bucket, the versions, the week's spend, who uses it, recent grades
//	GET    /view/evals/{eval}/grades                 quality.read   ?revision (required), window, limit, after: the matrix's cell: the monitors' grades on the revision, {mean, n}, threshold, readable n, each grade's checks
//	GET    /view/monitors                            quality.read   paged: each monitor's policy and this week's counters; the evals no monitor runs
//	GET    /view/monitors/{id}                       quality.read   ?days=7|30, limit, after: the policy, the counters per day, per eval {mean, n} this week, the due list, recent grades
//	GET    /view/sessions/{id}                       quality.read   the session's grades, its matches not graded (sampled out, clipped) and due, its probes, its cases
//	GET    /view/ingresses/{name}                    quality.read   ?window: per eval the monitors' grades by the session's revision, with the prior span
//	(the views are read by the console at /v1/admin/apps/{app}/view/quality/…, the edge's rule)
//	GET    /runs                                     quality.read   ?owner=probe|experiment|benchmark, ?id=, ?status; paged: every owner's runs, one row each
//	GET    /runs/{run}                               quality.read   any run, a probe's too ({owner: {kind, id}, arms, ...})
//	GET    /runs/{run}/replays                       quality.read
//	GET    /probes                                   quality.read   paged
//	POST   /probes                                   quality.run    {session, at, revision?, overlay?, base?, intercepts?, seed?, scenario?, until?, label?, wait?}: 200 {probe, replay, base?} when it is in, else 202 {probe}
//	GET    /probes/{id}                              quality.read   {probe, replay?, base?}
//	DELETE /probes/{id}                              quality.run
//	POST   /probes/{id}/keep                         quality.write  {name?, experiment | benchmark}: the point as a case
//	POST   /probes/{id}/formalize                    quality.write  {question, evals? (default: those that fired on its replay), objective?, holdout?}: {experiment, case}
//	POST   /evals/{eval}/matches                     quality.read   {window?: {since?, until?}, revision?, ingress?, partition?, labels?, open?, limit?, after?}: paged hits {session, slice, preview}, newest session first
//	POST   /experiments/{id}/gather/run              quality.write  its saved gather run: the hits not kept or skipped, and last_run recorded
//	POST   /experiments/{id}/gather/skip             quality.write  {session, from}: a hit skipped, remembered
//	(POST /cases with hit: {eval?, session, from, to?} keeps a hit: the slice, its prefix, the tool calls it records as stubs, the source the hit)
//	GET    /monitors                                 quality.read   paged, by id
//	GET    /monitors/{id}                            quality.read
//	PUT    /monitors/{id}                            quality.write  {name?, note?, on?, filter?: {ingress?, revision?, partition?, labels?}, sample?: {rate?, ceiling?}, evals, trigger: {kind, duration?}}
//	DELETE /monitors/{id}                            quality.write  its grades, matches and counters stay
//	POST   /monitors/{id}/on                         quality.write
//	POST   /monitors/{id}/off                        quality.write
//	GET    /monitors/{id}/due                        quality.read   paged: its due grades, soonest first, each with its reason (after …, quiet since …, at close)
//	GET    /monitors/{id}/graded                     quality.read   paged: the matches it graded, newest first, each its value and cost
func (m *Module) Routes() []module.Route {
	op := domain.ModuleNeedsOperator
	r := func(method, path, action string, h func(http.ResponseWriter, *http.Request, module.Request) error) module.Route {
		return module.Route{Method: method, Path: path, Action: action, Needs: op, Handler: h}
	}
	routes := []module.Route{
		r(http.MethodGet, "/evals", ActionRead, m.listEvals),
		r(http.MethodGet, "/evals/{eval}", ActionRead, m.getEval),
		r(http.MethodPut, "/evals/{eval}", ActionWrite, m.putEval),
		r(http.MethodDelete, "/evals/{eval}", ActionWrite, m.deleteEval),
		r(http.MethodPost, "/grades", ActionRun, m.gradeSession),
		r(http.MethodGet, "/grades", ActionRead, m.listGrades),
		r(http.MethodGet, "/cases", ActionRead, m.listCases),
		r(http.MethodPost, "/cases", ActionWrite, m.createCase),
		r(http.MethodGet, "/cases/{id}", ActionRead, m.getCase),
		r(http.MethodPut, "/cases/{id}", ActionWrite, m.putCase),
		r(http.MethodDelete, "/cases/{id}", ActionWrite, m.deleteCase),
		r(http.MethodPost, "/cases/{id}/keep", ActionWrite, m.keepCase),
		r(http.MethodGet, "/prefixes/{digest}", ActionRead, m.getPrefix),
		r(http.MethodGet, "/benchmarks", ActionRead, m.listBenchmarks),
		r(http.MethodGet, "/benchmarks/{name}", ActionRead, m.getBenchmark),
		r(http.MethodPut, "/benchmarks/{name}", ActionWrite, m.putBenchmark),
		r(http.MethodDelete, "/benchmarks/{name}", ActionWrite, m.deleteBenchmark),
		r(http.MethodGet, "/benchmarks/{name}/cases", ActionRead, m.ownedCases(ownerBenchmark)),
		r(http.MethodPut, "/benchmarks/{name}/cases/{case}", ActionWrite, m.markCase(func(r *http.Request) Owner { return Owner{Benchmark: r.PathValue("name")} })),
		r(http.MethodDelete, "/benchmarks/{name}/cases/{case}", ActionWrite, m.removeBenchmarkCase),
		r(http.MethodPost, "/benchmarks/{name}/runs", ActionRun, m.runBenchmark),
		r(http.MethodGet, "/benchmarks/{name}/runs", ActionRead, m.listRuns(ownerBenchmark)),
		r(http.MethodGet, "/experiments", ActionRead, m.listExperiments),
		r(http.MethodPost, "/experiments", ActionWrite, m.newExperiment),
		r(http.MethodGet, "/experiments/{id}", ActionRead, m.getExperiment),
		r(http.MethodDelete, "/experiments/{id}", ActionWrite, m.deleteExperiment),
		r(http.MethodGet, "/experiments/{id}/cases", ActionRead, m.ownedCases(ownerExperiment)),
		r(http.MethodPut, "/experiments/{id}/cases/{case}", ActionWrite, m.markCase(func(r *http.Request) Owner { return Owner{Experiment: r.PathValue("id")} })),
		r(http.MethodGet, "/experiments/{id}/candidates", ActionRead, m.listCandidates),
		r(http.MethodPost, "/experiments/{id}/candidates", ActionWrite, m.addCandidate),
		r(http.MethodPost, "/experiments/{id}/candidates/{c}/drop", ActionWrite, m.dropCandidate),
		r(http.MethodPost, "/experiments/{id}/candidates/{c}/restore", ActionWrite, m.restoreCandidate),
		r(http.MethodPut, "/experiments/{id}/gather", ActionWrite, m.setGather),
		r(http.MethodPost, "/experiments/{id}/runs", ActionRun, m.runExperiment),
		r(http.MethodGet, "/experiments/{id}/runs", ActionRead, m.listRuns(ownerExperiment)),
		r(http.MethodPost, "/experiments/{id}/holdout", ActionRun, m.holdout),
		withScopes(r(http.MethodPost, "/experiments/{id}/conclude", ActionWrite, m.conclude), domain.ScopeSettingsWrite),
		r(http.MethodGet, "/view/experiments", ActionRead, m.experimentRowsView),
		r(http.MethodGet, "/view/experiments/{id}", ActionRead, m.experimentView),
		r(http.MethodGet, "/view/experiments/{id}/candidates", ActionRead, m.candidatesView),
		r(http.MethodGet, "/view/experiments/{id}/cases", ActionRead, m.casesView),
		r(http.MethodGet, "/view/benchmarks", ActionRead, m.heatmap),
		r(http.MethodGet, "/view/benchmarks/{name}", ActionRead, m.benchmarkView),
		r(http.MethodGet, "/view/runs/{run}", ActionRead, m.runView),
		r(http.MethodGet, "/view/runs/{run}/{case}/{arm}", ActionRead, m.cellView),
		r(http.MethodGet, "/view/probes", ActionRead, m.probesView),
		r(http.MethodGet, "/view", ActionRead, m.hubView),
		r(http.MethodGet, "/view/evals", ActionRead, m.evalsView),
		r(http.MethodGet, "/view/evals/{eval}", ActionRead, m.evalView),
		r(http.MethodGet, "/view/evals/{eval}/grades", ActionRead, m.cellGradesView),
		r(http.MethodGet, "/view/monitors", ActionRead, m.monitorsView),
		r(http.MethodGet, "/view/monitors/{id}", ActionRead, m.monitorView),
		r(http.MethodGet, "/view/sessions/{id}", ActionRead, m.sessionView),
		r(http.MethodGet, "/view/ingresses/{name}", ActionRead, m.ingressView),
		r(http.MethodGet, "/runs", ActionRead, m.listRuns(ownerAny)),
		r(http.MethodGet, "/runs/{run}", ActionRead, m.getRun(ownerAny)),
		r(http.MethodGet, "/runs/{run}/replays", ActionRead, m.listReplays(ownerAny)),
		r(http.MethodGet, "/probes", ActionRead, m.listProbes),
		r(http.MethodPost, "/probes", ActionRun, m.probe),
		r(http.MethodGet, "/probes/{id}", ActionRead, m.getProbe),
		r(http.MethodDelete, "/probes/{id}", ActionRun, m.deleteProbe),
		r(http.MethodPost, "/probes/{id}/keep", ActionWrite, m.keepProbe),
		r(http.MethodPost, "/probes/{id}/formalize", ActionWrite, m.formalizeProbe),
		r(http.MethodPost, "/evals/{eval}/matches", ActionRead, m.findMatches),
		r(http.MethodPost, "/experiments/{id}/gather/run", ActionWrite, m.runGather),
		r(http.MethodPost, "/experiments/{id}/gather/skip", ActionWrite, m.skipHit),
		r(http.MethodGet, "/monitors", ActionRead, m.listMonitors),
		r(http.MethodGet, "/monitors/{id}", ActionRead, m.getMonitor),
		r(http.MethodPut, "/monitors/{id}", ActionWrite, m.putMonitor),
		r(http.MethodDelete, "/monitors/{id}", ActionWrite, m.deleteMonitor),
		r(http.MethodPost, "/monitors/{id}/on", ActionWrite, m.monitorOn(true)),
		r(http.MethodPost, "/monitors/{id}/off", ActionWrite, m.monitorOn(false)),
		r(http.MethodGet, "/monitors/{id}/due", ActionRead, m.monitorDue),
		r(http.MethodGet, "/monitors/{id}/graded", ActionRead, m.monitorGraded),
	}
	for _, o := range []owner{ownerBenchmark, ownerExperiment} {
		base := o.prefix() + "/runs/{run}"
		routes = append(routes,
			r(http.MethodGet, base, ActionRead, m.getRun(o)),
			r(http.MethodGet, base+"/replays", ActionRead, m.listReplays(o)),
			r(http.MethodPost, base+"/cancel", ActionRun, m.cancelRun(o)),
			r(http.MethodDelete, base, ActionRun, m.dropRun(o)),
		)
	}
	return routes
}

// withScopes is rt asking the caller for scopes beside its action.
func withScopes(rt module.Route, scopes ...string) module.Route {
	rt.Scopes = scopes
	return rt
}

// MaxBody bounds a route's JSON body.
const MaxBody = 8 << 20

// MaxPage bounds a page of a listing.
const MaxPage = 500

// List is a listing on the wire.
type List[T any] struct {
	Items []T `json:"items"`
}

// writeView writes a view's body with the environment's name on it (env),
// when the node names one: every console view carries it.
func (m *Module) writeView(w http.ResponseWriter, v any) error {
	if m.d.Env == "" {
		return writeJSON(w, http.StatusOK, v)
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return domain.Internal("encode the view", err)
	}
	var body map[string]json.RawMessage
	if json.Unmarshal(raw, &body) != nil || body == nil {
		return writeJSON(w, http.StatusOK, json.RawMessage(raw)) // not an object: as it is
	}
	env, _ := json.Marshal(m.d.Env)
	body["env"] = env
	return writeJSON(w, http.StatusOK, body)
}

// writeJSON marshals v before the header goes out and answers it with its
// Content-Length, so a body cut in transit is a short read the caller sees
// (docs/uplink-protocol.md §3.4); a value that cannot be marshalled is the
// route's internal error, answered as the envelope.
func writeJSON(w http.ResponseWriter, status int, v any) error {
	var buf bytes.Buffer
	if err := json.NewEncoder(&buf).Encode(v); err != nil {
		return domain.Internal("encode the response", err)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(buf.Len()))
	w.WriteHeader(status)
	_, err := w.Write(buf.Bytes())
	return err
}

// decode reads a bounded JSON body into v, refusing a field v does not
// have (a typo is a mistake, never a silent default).
func decode(r *http.Request, v any, shape string) error {
	if r.Body == nil {
		return domain.Invalid("the body is "+shape, domain.FieldDetail("", "required", "a JSON body"))
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, MaxBody+1))
	if err != nil {
		return domain.Invalid("unreadable body", domain.FieldDetail("", "format", err.Error()))
	}
	if len(body) > MaxBody {
		return domain.Invalid("the body is too large", domain.FieldDetail("", "too_large", "at most "+strconv.Itoa(MaxBody)+" bytes"))
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return domain.Invalid("the body is "+shape, domain.FieldDetail("", "required", "a JSON body"))
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return domain.Invalid("the body is "+shape, domain.FieldDetail("", "format", err.Error()))
	}
	return nil
}

// decodeOptional is decode for a body that may be empty (v stays as it is).
func decodeOptional(r *http.Request, v any, shape string) error {
	if r.Body == nil {
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, MaxBody+1))
	if err != nil {
		return domain.Invalid("unreadable body", domain.FieldDetail("", "format", err.Error()))
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	return decode(r, v, shape)
}

func by(req module.Request) string { return req.Caller.Identity.Subject }

func app(req module.Request) string { return req.Scope.App }

// paging reads ?limit= (1 to MaxPage; none: MaxPage) and ?after=.
func paging(r *http.Request) (int, string, error) {
	q := r.URL.Query()
	limit := MaxPage
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > MaxPage {
			return 0, "", domain.Invalid("limit is a count", domain.FieldDetail("limit", "range", "1 to "+strconv.Itoa(MaxPage)))
		}
		limit = n
	}
	return limit, q.Get("after"), nil
}

// writePage answers items paged as the request asks.
func writePage[T any](w http.ResponseWriter, r *http.Request, items []T, key func(T) string) error {
	limit, after, err := paging(r)
	if err != nil {
		return err
	}
	p, err := page(items, key, limit, after)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, p)
}

// ---- cases ----

func (m *Module) listCases(w http.ResponseWriter, r *http.Request, req module.Request) error {
	q := r.URL.Query()
	cs, err := m.ListCases(r.Context(), app(req), CaseFilter{Experiment: q.Get("experiment"), Benchmark: q.Get("benchmark")})
	if err != nil {
		return err
	}
	return writePage(w, r, cs, func(c Case) string { return c.ID })
}

func (m *Module) createCase(w http.ResponseWriter, r *http.Request, req module.Request) error {
	var b CaseBody
	if err := decode(r, &b, "a case: {experiment | benchmark, name, origin | hit: {eval?, session, from, to?}, slice?, intercepts?, scenario?, seed?, feed?: {kind, items?, persona?, goal?, turns?, participant?}, until?}"); err != nil {
		return err
	}
	c := Case{Name: b.Name, Origin: b.Origin, Slice: b.Slice, Intercepts: b.Intercepts, Scenario: b.Scenario, Seed: b.Seed, Feed: b.Feed, Until: b.Until}
	var err error
	if b.Hit != nil {
		c, err = m.KeepHit(r.Context(), app(req), by(req), b.Owner, c, *b.Hit)
	} else {
		c, err = m.CreateCase(r.Context(), app(req), by(req), b.Owner, c)
	}
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusCreated, c)
}

func (m *Module) getCase(w http.ResponseWriter, r *http.Request, req module.Request) error {
	c, err := m.GetCase(r.Context(), app(req), r.PathValue("id"))
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, c)
}

func (m *Module) putCase(http.ResponseWriter, *http.Request, module.Request) error {
	return domain.Conflict(CodeCaseImmutable, "a case is immutable: an edit is a new case (POST …/cases); an experiment's case is held out or tuned on through PUT …/experiments/{id}/cases/{case}").WithRetryable(false)
}

func (m *Module) deleteCase(w http.ResponseWriter, r *http.Request, req module.Request) error {
	if err := m.DeleteCase(r.Context(), app(req), r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (m *Module) keepCase(w http.ResponseWriter, r *http.Request, req module.Request) error {
	var b Owner
	if err := decode(r, &b, "a keep: {experiment | benchmark}"); err != nil {
		return err
	}
	c, err := m.KeepCase(r.Context(), app(req), by(req), r.PathValue("id"), b)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusCreated, c)
}

func (m *Module) getPrefix(w http.ResponseWriter, r *http.Request, req module.Request) error {
	digest := r.PathValue("digest")
	data, err := m.Prefix(r.Context(), app(req), digest)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", domain.ArchiveMime)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Header().Set("ETag", `"`+digest+`"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
	return nil
}

func (m *Module) ownedCases(o owner) handler {
	return func(w http.ResponseWriter, r *http.Request, req module.Request) error {
		f := CaseFilter{Benchmark: r.PathValue("name"), Experiment: r.PathValue("id")}
		if o == ownerBenchmark {
			if _, err := m.GetBenchmark(r.Context(), app(req), f.Benchmark); err != nil {
				return err
			}
		} else if _, err := m.GetExperiment(r.Context(), app(req), f.Experiment); err != nil {
			return err
		}
		cs, err := m.ListCases(r.Context(), app(req), f)
		if err != nil {
			return err
		}
		return writeJSON(w, http.StatusOK, List[Case]{Items: cs})
	}
}

func (m *Module) markCase(owner func(*http.Request) Owner) handler {
	return func(w http.ResponseWriter, r *http.Request, req module.Request) error {
		var k CaseMarks
		if err := decode(r, &k, "a case's marks: {holdout?: true | false, regression?: true | false}"); err != nil {
			return err
		}
		c, err := m.MarkCase(r.Context(), app(req), owner(r), r.PathValue("case"), k)
		if err != nil {
			return err
		}
		return writeJSON(w, http.StatusOK, c)
	}
}

// ---- benchmarks ----

func (m *Module) listBenchmarks(w http.ResponseWriter, r *http.Request, req module.Request) error {
	bs, err := m.ListBenchmarks(r.Context(), app(req))
	if err != nil {
		return err
	}
	return writePage(w, r, bs, func(b Benchmark) string { return b.Name })
}

func (m *Module) getBenchmark(w http.ResponseWriter, r *http.Request, req module.Request) error {
	b, err := m.GetBenchmark(r.Context(), app(req), r.PathValue("name"))
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, b)
}

func (m *Module) putBenchmark(w http.ResponseWriter, r *http.Request, req module.Request) error {
	var b BenchmarkBody
	if err := decodeOptional(r, &b, "a benchmark: {note?, every_revision?, bands?: {good, acceptable}}"); err != nil {
		return err
	}
	bm, err := m.PutBenchmark(r.Context(), app(req), by(req), r.PathValue("name"), b)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, bm)
}

func (m *Module) deleteBenchmark(w http.ResponseWriter, r *http.Request, req module.Request) error {
	if err := m.DeleteBenchmark(r.Context(), app(req), r.PathValue("name")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (m *Module) removeBenchmarkCase(w http.ResponseWriter, r *http.Request, req module.Request) error {
	c, err := m.GetCase(r.Context(), app(req), r.PathValue("case"))
	if err != nil {
		return err
	}
	if c.Benchmark != r.PathValue("name") {
		return CaseNotFound(c.ID)
	}
	if err := m.DeleteCase(r.Context(), app(req), c.ID); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (m *Module) runBenchmark(w http.ResponseWriter, r *http.Request, req module.Request) error {
	var b BenchmarkRunBody
	if err := decodeOptional(r, &b, "a run: {revisions?: [n, ...], label?, policy?, space?}"); err != nil {
		return err
	}
	run, err := m.RunBenchmark(r.Context(), app(req), by(req), r.PathValue("name"), b)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusAccepted, run)
}

func (m *Module) heatmap(w http.ResponseWriter, r *http.Request, req module.Request) error {
	n := 0
	if v := r.URL.Query().Get("revisions"); v != "" {
		var err error
		if n, err = strconv.Atoi(v); err != nil || n < 1 {
			return domain.Invalid("the query is malformed", domain.FieldDetail("revisions", "format", "a count of revisions, 1 or more"))
		}
	}
	h, err := m.BenchmarkHeatmap(r.Context(), app(req), n)
	if err != nil {
		return err
	}
	return m.writeView(w, h)
}

func pagingOf(r *http.Request) (Paging, error) {
	limit, after, err := paging(r)
	return Paging{Limit: limit, After: after}, err
}

func (m *Module) benchmarkView(w http.ResponseWriter, r *http.Request, req module.Request) error {
	v, err := m.BenchmarkView(r.Context(), app(req), r.PathValue("name"))
	if err != nil {
		return err
	}
	return m.writeView(w, v)
}

func (m *Module) candidatesView(w http.ResponseWriter, r *http.Request, req module.Request) error {
	p, err := pagingOf(r)
	if err != nil {
		return err
	}
	v, err := m.CandidatesView(r.Context(), app(req), r.PathValue("id"), p)
	if err != nil {
		return err
	}
	return m.writeView(w, v)
}

func (m *Module) casesView(w http.ResponseWriter, r *http.Request, req module.Request) error {
	p, err := pagingOf(r)
	if err != nil {
		return err
	}
	v, err := m.CasesView(r.Context(), app(req), r.PathValue("id"), p)
	if err != nil {
		return err
	}
	return m.writeView(w, v)
}

func (m *Module) runView(w http.ResponseWriter, r *http.Request, req module.Request) error {
	v, err := m.RunView(r.Context(), app(req), r.PathValue("run"))
	if err != nil {
		return err
	}
	return m.writeView(w, v)
}

func (m *Module) cellView(w http.ResponseWriter, r *http.Request, req module.Request) error {
	v, err := m.CellView(r.Context(), app(req), r.PathValue("run"), r.PathValue("case"), r.PathValue("arm"))
	if err != nil {
		return err
	}
	return m.writeView(w, v)
}

func (m *Module) probesView(w http.ResponseWriter, r *http.Request, req module.Request) error {
	p, err := pagingOf(r)
	if err != nil {
		return err
	}
	v, err := m.ProbesView(r.Context(), app(req), p)
	if err != nil {
		return err
	}
	return m.writeView(w, v)
}

// ---- runs, under their owner ----

// owner is what a run's routes are under: its benchmark, its experiment,
// or any owner (/runs, where a probe's run is read as a run too).
type owner int

const (
	ownerBenchmark owner = iota
	ownerExperiment
	ownerAny
)

func (o owner) prefix() string {
	switch o {
	case ownerBenchmark:
		return "/benchmarks/{name}"
	case ownerAny:
		return ""
	}
	return "/experiments/{id}"
}

// filter is the run filter of the owner the request names (under /runs,
// the query's owner and id).
func (o owner) filter(r *http.Request) RunFilter {
	switch o {
	case ownerBenchmark:
		return RunFilter{Owner: OfBenchmark(r.PathValue("name"))}
	case ownerAny:
		return RunFilter{Owner: RunOwner{Kind: r.URL.Query().Get("owner"), ID: r.URL.Query().Get("id")}}
	}
	return RunFilter{Owner: OfExperiment(r.PathValue("id"))}
}

// ownedRun is the run the request names, under the owner it names
// (not_found.quality_run for one of another owner).
func (m *Module) ownedRun(r *http.Request, req module.Request, o owner) (Run, error) {
	id := r.PathValue("run")
	run, err := m.GetRun(r.Context(), app(req), id)
	if err != nil {
		return Run{}, err
	}
	if !o.filter(r).Matches(run) {
		return Run{}, RunNotFound(id)
	}
	return run, nil
}

type handler = func(http.ResponseWriter, *http.Request, module.Request) error

func (m *Module) listRuns(o owner) handler {
	return func(w http.ResponseWriter, r *http.Request, req module.Request) error {
		f := o.filter(r)
		f.Status = RunStatus(r.URL.Query().Get("status"))
		switch f.Status {
		case "", RunPlanned, RunRunning, RunDone, RunFailed, RunCancelled:
		default:
			return domain.Invalid("an unknown status", domain.FieldDetail("status", "enum", "planned | running | done | failed | cancelled"))
		}
		switch o {
		case ownerBenchmark:
			if _, err := m.GetBenchmark(r.Context(), app(req), f.Owner.ID); err != nil {
				return err
			}
		case ownerExperiment:
			if _, err := m.GetExperiment(r.Context(), app(req), f.Owner.ID); err != nil {
				return err
			}
		default:
			switch f.Owner.Kind {
			case "", OwnerProbe, OwnerExperiment, OwnerBenchmark:
			default:
				return domain.Invalid("an unknown owner", domain.FieldDetail("owner", "enum", "probe | experiment | benchmark"))
			}
		}
		rs, err := m.ListRuns(r.Context(), app(req), f)
		if err != nil {
			return err
		}
		return writePage(w, r, rs, func(x Run) string { return x.ID })
	}
}

func (m *Module) getRun(o owner) handler {
	return func(w http.ResponseWriter, r *http.Request, req module.Request) error {
		run, err := m.ownedRun(r, req, o)
		if err != nil {
			return err
		}
		return writeJSON(w, http.StatusOK, run)
	}
}

func (m *Module) listReplays(o owner) handler {
	return func(w http.ResponseWriter, r *http.Request, req module.Request) error {
		run, err := m.ownedRun(r, req, o)
		if err != nil {
			return err
		}
		rs, err := m.Replays(r.Context(), app(req), run.ID)
		if err != nil {
			return err
		}
		return writeJSON(w, http.StatusOK, List[Replay]{Items: rs})
	}
}

func (m *Module) cancelRun(o owner) handler {
	return func(w http.ResponseWriter, r *http.Request, req module.Request) error {
		run, err := m.ownedRun(r, req, o)
		if err != nil {
			return err
		}
		if run, err = m.CancelRun(r.Context(), app(req), run.ID); err != nil {
			return err
		}
		return writeJSON(w, http.StatusOK, run)
	}
}

func (m *Module) dropRun(o owner) handler {
	return func(w http.ResponseWriter, r *http.Request, req module.Request) error {
		run, err := m.ownedRun(r, req, o)
		if err != nil {
			return err
		}
		if err := m.DropRun(r.Context(), app(req), run.ID); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
}

// ---- experiments ----

// experimentStatus is the query's status ("" any).
func experimentStatus(r *http.Request) (ExperimentStatus, error) {
	status := ExperimentStatus(r.URL.Query().Get("status"))
	switch status {
	case "", ExperimentProposed, ExperimentTesting, ExperimentConcluded:
		return status, nil
	}
	return "", domain.Invalid("an unknown status", domain.FieldDetail("status", "enum", "proposed | testing | concluded"))
}

func (m *Module) listExperiments(w http.ResponseWriter, r *http.Request, req module.Request) error {
	status, err := experimentStatus(r)
	if err != nil {
		return err
	}
	es, err := m.ListExperiments(r.Context(), app(req), status)
	if err != nil {
		return err
	}
	return writePage(w, r, es, func(x Experiment) string { return x.ID })
}

func (m *Module) experimentRowsView(w http.ResponseWriter, r *http.Request, req module.Request) error {
	status, err := experimentStatus(r)
	if err != nil {
		return err
	}
	rows, err := m.ExperimentRows(r.Context(), app(req), status)
	if err != nil {
		return err
	}
	limit, after, err := paging(r)
	if err != nil {
		return err
	}
	p, err := page(rows, func(x ExperimentRow) string { return x.ID }, limit, after)
	if err != nil {
		return err
	}
	return m.writeView(w, p)
}

func (m *Module) newExperiment(w http.ResponseWriter, r *http.Request, req module.Request) error {
	var b ExperimentBody
	if err := decode(r, &b, "an experiment: {question, base?: {revision | label}, evals?, objective?, gather?, holdout?: {share, seed}, cases?, candidates?: [{overlay, note?}]}"); err != nil {
		return err
	}
	e, err := m.NewExperiment(r.Context(), app(req), by(req), b)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusCreated, e)
}

func (m *Module) getExperiment(w http.ResponseWriter, r *http.Request, req module.Request) error {
	e, err := m.GetExperiment(r.Context(), app(req), r.PathValue("id"))
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, e)
}

func (m *Module) deleteExperiment(w http.ResponseWriter, r *http.Request, req module.Request) error {
	if err := m.DeleteExperiment(r.Context(), app(req), r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (m *Module) experimentView(w http.ResponseWriter, r *http.Request, req module.Request) error {
	rep, err := m.ExperimentView(r.Context(), app(req), r.PathValue("id"))
	if err != nil {
		return err
	}
	return m.writeView(w, rep)
}

func (m *Module) listCandidates(w http.ResponseWriter, r *http.Request, req module.Request) error {
	all := false
	switch raw := r.URL.Query().Get("all"); raw {
	case "", "false":
	case "true":
		all = true
	default:
		return domain.Invalid("all is true or false", domain.FieldDetail("all", "format", raw))
	}
	cs, err := m.Candidates(r.Context(), app(req), r.PathValue("id"), all)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, List[Candidate]{Items: cs})
}

func (m *Module) addCandidate(w http.ResponseWriter, r *http.Request, req module.Request) error {
	var b CandidateBody
	if err := decode(r, &b, "a candidate: {overlay, note?}"); err != nil {
		return err
	}
	_, c, err := m.AddCandidate(r.Context(), app(req), by(req), r.PathValue("id"), b)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusCreated, c)
}

func (m *Module) dropCandidate(w http.ResponseWriter, r *http.Request, req module.Request) error {
	e, err := m.DropCandidate(r.Context(), app(req), r.PathValue("id"), r.PathValue("c"))
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, e)
}

func (m *Module) restoreCandidate(w http.ResponseWriter, r *http.Request, req module.Request) error {
	e, err := m.RestoreCandidate(r.Context(), app(req), r.PathValue("id"), r.PathValue("c"))
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, e)
}

func (m *Module) setGather(w http.ResponseWriter, r *http.Request, req module.Request) error {
	var b Gather
	if err := decode(r, &b, "a gather: {eval, window?, revision?, ingress?, labels?, open?, limit?}"); err != nil {
		return err
	}
	e, err := m.SetGather(r.Context(), app(req), r.PathValue("id"), b)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, e)
}

func (m *Module) runExperiment(w http.ResponseWriter, r *http.Request, req module.Request) error {
	var b ExperimentRunBody
	if err := decodeOptional(r, &b, "a run: {candidates?, label?, policy?, space?}"); err != nil {
		return err
	}
	run, err := m.RunExperiment(r.Context(), app(req), by(req), r.PathValue("id"), b)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusAccepted, run)
}

func (m *Module) holdout(w http.ResponseWriter, r *http.Request, req module.Request) error {
	var b HoldoutBody
	if err := decodeOptional(r, &b, "a holdout run: {candidates?, label?, policy?}"); err != nil {
		return err
	}
	run, err := m.Holdout(r.Context(), app(req), by(req), r.PathValue("id"), b)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusAccepted, run)
}

func (m *Module) conclude(w http.ResponseWriter, r *http.Request, req module.Request) error {
	var b ConcludeBody
	if err := decode(r, &b, "a conclusion: {promote: <cN>, from?: latest | tested, note?} or {abandon: true, note?}"); err != nil {
		return err
	}
	out, err := m.Conclude(r.Context(), app(req), by(req), r.PathValue("id"), b)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, out)
}

// ---- probes ----

// ProbeBody is what POST /probes takes: the probe (ProbeSpec) and how long
// the call waits for its replay (wait, a duration; default 60s).
type ProbeBody struct {
	ProbeSpec
	Wait domain.Duration `json:"wait"`
}

func (m *Module) listProbes(w http.ResponseWriter, r *http.Request, req module.Request) error {
	ps, err := m.ListProbes(r.Context(), app(req))
	if err != nil {
		return err
	}
	return writePage(w, r, ps, func(x Run) string { return x.ID })
}

func (m *Module) probe(w http.ResponseWriter, r *http.Request, req module.Request) error {
	var b ProbeBody
	if err := decode(r, &b, "a probe: {session, at, revision?, overlay?, base?, intercepts?, seed?, scenario?, until?, label?, wait?}"); err != nil {
		return err
	}
	wait := time.Duration(b.Wait)
	switch {
	case wait < 0 || wait > MaxProbeWait:
		return domain.Invalid("the wait is out of range", domain.FieldDetail("wait", "range", "0 (the default, "+DefaultProbeWait.String()+") to "+MaxProbeWait.String()))
	case wait == 0:
		wait = DefaultProbeWait
	}
	run, err := m.Probe(r.Context(), app(req), by(req), b.ProbeSpec)
	if err != nil {
		return err
	}
	select {
	case <-m.Settled(run.ID):
	case <-m.d.After(wait):
	case <-r.Context().Done():
		return r.Context().Err()
	}
	ans, err := m.GetProbe(r.Context(), app(req), run.ID)
	if err != nil {
		return err
	}
	if !ans.Probe.Status.Final() {
		return writeJSON(w, http.StatusAccepted, ProbeAnswer{Probe: ans.Probe})
	}
	return writeJSON(w, http.StatusOK, ans)
}

func (m *Module) getProbe(w http.ResponseWriter, r *http.Request, req module.Request) error {
	ans, err := m.GetProbe(r.Context(), app(req), r.PathValue("id"))
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, ans)
}

func (m *Module) deleteProbe(w http.ResponseWriter, r *http.Request, req module.Request) error {
	if err := m.DeleteProbe(r.Context(), app(req), r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (m *Module) keepProbe(w http.ResponseWriter, r *http.Request, req module.Request) error {
	var b KeepBody
	if err := decode(r, &b, "a keep: {name?, experiment | benchmark}"); err != nil {
		return err
	}
	c, err := m.KeepProbe(r.Context(), app(req), by(req), r.PathValue("id"), b)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusCreated, c)
}

func (m *Module) formalizeProbe(w http.ResponseWriter, r *http.Request, req module.Request) error {
	var b FormalizeBody
	if err := decode(r, &b, "a formalize: {question, evals?, objective?, holdout?: {share, seed}}"); err != nil {
		return err
	}
	out, err := m.FormalizeProbe(r.Context(), app(req), by(req), r.PathValue("id"), b)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusCreated, out)
}

// ---- evals and grades (docs/2026-11-08-design-eval-v2.md §6) ----

// GradeBody is what POST /grades takes: the eval to grade by and the
// session to grade.
type GradeBody struct {
	Eval    string `json:"eval"`
	Session string `json:"session"`
}

// GradesPage is what GET /grades answers: a page of the eval's grades,
// newest first; next, the cursor of the page after it (none: the last);
// and the aggregate of every grade the filter holds (not the page's),
// grouped as by and bucket say (by revision, unbucketed, by default).
type GradesPage struct {
	Items     []Grade          `json:"items"`
	Next      string           `json:"next,omitempty"`
	Aggregate []GradeAggregate `json:"aggregate"`
}

// MaxGradesPage bounds a page of grades.
const MaxGradesPage = 500

func (m *Module) listEvals(w http.ResponseWriter, r *http.Request, req module.Request) error {
	es, err := m.ListEvals(r.Context(), app(req))
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, List[Eval]{Items: es})
}

// versionParam reads ?version= (0 for none).
func versionParam(r *http.Request) (int, error) {
	raw := r.URL.Query().Get("version")
	if raw == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 {
		return 0, domain.Invalid("version is an eval's version", domain.FieldDetail("version", "format", "1 or more: "+raw))
	}
	return n, nil
}

func (m *Module) getEval(w http.ResponseWriter, r *http.Request, req module.Request) error {
	v, err := versionParam(r)
	if err != nil {
		return err
	}
	e, err := m.GetEval(r.Context(), app(req), r.PathValue("eval"), v)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, e)
}

func (m *Module) putEval(w http.ResponseWriter, r *http.Request, req module.Request) error {
	var b EvalBody
	if err := decode(r, &b, "an eval: {note?, matcher: {when, once?, window?, context?}, checks?, judge?: {agent?, rubric?, score?}, rule?}"); err != nil {
		return err
	}
	e, err := m.PutEval(r.Context(), app(req), by(req), r.PathValue("eval"), b)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, e)
}

func (m *Module) deleteEval(w http.ResponseWriter, r *http.Request, req module.Request) error {
	if err := m.DeleteEval(r.Context(), app(req), r.PathValue("eval")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (m *Module) gradeSession(w http.ResponseWriter, r *http.Request, req module.Request) error {
	var b GradeBody
	if err := decode(r, &b, "a grade: {eval, session}"); err != nil {
		return err
	}
	var ds []domain.Detail
	if b.Eval = strings.TrimSpace(b.Eval); b.Eval == "" {
		ds = append(ds, domain.FieldDetail("eval", "required", "an eval of the app"))
	}
	if b.Session = strings.TrimSpace(b.Session); b.Session == "" {
		ds = append(ds, domain.FieldDetail("session", "required", "a session of the app"))
	}
	if len(ds) > 0 {
		return domain.Invalid("the grade is malformed", ds...)
	}
	gs, err := m.GradeSession(r.Context(), app(req), b.Eval, b.Session)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, List[Grade]{Items: gs})
}

func (m *Module) listGrades(w http.ResponseWriter, r *http.Request, req module.Request) error {
	q := r.URL.Query()
	var ds []domain.Detail
	eval := q.Get("eval")
	if eval == "" {
		ds = append(ds, domain.FieldDetail("eval", "required", "the eval whose grades to list"))
	}
	f := GradeFilter{Session: q.Get("session"), Run: q.Get("run")}
	switch raw := q.Get("live"); raw {
	case "", "false":
	case "true":
		f.Live = true
	default:
		ds = append(ds, domain.FieldDetail("live", "format", "true or false: "+raw))
	}
	var err error
	if f.Version, err = versionParam(r); err != nil {
		return err
	}
	for name, t := range map[string]*time.Time{"since": &f.Since, "until": &f.Until} {
		if raw := q.Get(name); raw != "" {
			if *t, err = time.Parse(time.RFC3339Nano, raw); err != nil {
				ds = append(ds, domain.FieldDetail(name, "format", "an RFC 3339 time: "+raw))
			}
		}
	}
	limit := MaxGradesPage
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > MaxGradesPage {
			ds = append(ds, domain.FieldDetail("limit", "range", "1 to "+strconv.Itoa(MaxGradesPage)))
		}
		limit = n
	}
	if raw := q.Get("after"); raw != "" {
		c, ok := decodeCursor(raw)
		if !ok {
			ds = append(ds, domain.FieldDetail("after", "format", "a next of a page before"))
		}
		f.After = &c
	}
	groupBy := q.Get("by")
	switch groupBy {
	case "":
		groupBy = ByRevision
	case ByRevision, ByArm, BySource:
	default:
		ds = append(ds, domain.FieldDetail("by", "enum", "revision | arm | source"))
	}
	var bucket time.Duration
	if raw := q.Get("bucket"); raw != "" {
		if bucket, err = time.ParseDuration(raw); err != nil || bucket <= 0 {
			ds = append(ds, domain.FieldDetail("bucket", "format", "a duration (1h, 24h): "+raw))
		}
	}
	if len(ds) > 0 {
		return domain.Invalid("the grades' query is malformed", ds...)
	}
	ctx := r.Context()
	all := f
	all.After, all.Limit = nil, 0
	every, err := m.ListGrades(ctx, app(req), eval, all)
	if err != nil {
		return err
	}
	f.Limit = limit + 1
	pg, err := m.ListGrades(ctx, app(req), eval, f)
	if err != nil {
		return err
	}
	out := GradesPage{Items: pg, Aggregate: Aggregate(every, groupBy, bucket)}
	if len(pg) > limit {
		out.Items = pg[:limit]
		last := out.Items[limit-1]
		out.Next = encodeCursor(GradeCursor{MatchedAt: last.MatchedAt, Key: last.Key()})
	}
	return writeJSON(w, http.StatusOK, out)
}

// encodeCursor is a page's next: the last grade's place, opaque.
func encodeCursor(c GradeCursor) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(c.MatchedAt.UTC().UnixNano(), 10) + "|" + c.Key))
}

func decodeCursor(s string) (GradeCursor, bool) {
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return GradeCursor{}, false
	}
	at, key, ok := strings.Cut(string(b), "|")
	n, err := strconv.ParseInt(at, 10, 64)
	if !ok || err != nil {
		return GradeCursor{}, false
	}
	return GradeCursor{MatchedAt: time.Unix(0, n).UTC(), Key: key}, true
}
