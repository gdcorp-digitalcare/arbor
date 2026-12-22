package httpapi

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"

	"go.opentelemetry.io/otel/trace"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/usecase"
)

// listPartitions is GET /v1/admin/apps/{app}/partitions: an app's
// partitions (model.md §2), with their session and note counts and running
// session, and the mode the app's latest release declares.
func (s *Server) listPartitions(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.ListPartitions == nil {
		return domain.New("unavailable.partitions", "this node does not list partitions")
	}
	app := r.PathValue("app")
	parts, err := s.deps.ListPartitions.Do(r.Context(), app)
	if err != nil {
		return err
	}
	if parts == nil {
		parts = []domain.PartitionSummary{}
	}
	for i := range parts {
		parts[i].LastActivity = parts[i].LastActivity.UTC()
	}
	mode, err := s.deps.ListPartitions.Mode(r.Context(), app)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, struct {
		Mode       domain.PartitionMode      `json:"mode,omitempty"`
		Partitions []domain.PartitionSummary `json:"partitions"`
	}{mode, parts})
	return nil
}

// erasePartition is POST /v1/admin/apps/{app}/partitions/{key}/erase: the
// partition erased whole (usecase.ErasePartition), as the caller; the
// answer names the sessions purged and the blobs that went with them.
func (s *Server) erasePartition(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.ErasePartition == nil {
		return domain.New("unavailable.partitions", "this node does not erase partitions")
	}
	res, err := s.deps.ErasePartition.Do(r.Context(), usecase.ErasePartitionCmd{App: r.PathValue("app"), Partition: r.PathValue("key")})
	if err != nil {
		return err
	}
	// the erase's record: who erased which partition, and what went
	s.deps.Logger.InfoContext(r.Context(), "partition erased", slog.String(string(telemetry.KeyBundleApp), res.App), slog.String(string(telemetry.KeyPartition), res.Partition),
		slog.Int("erase.sessions", len(res.Sessions)), slog.Int("erase.imported", len(res.ImportedSessions)), slog.Int("erase.blobs", res.Blobs), slog.String(string(telemetry.KeyIdentity), domain.IdentityFrom(r.Context()).Subject))
	writeJSON(w, http.StatusOK, ErasePartitionView{App: res.App, Partition: res.Partition, Sessions: res.Sessions, ImportedSessions: res.ImportedSessions, Blobs: res.Blobs, Secrets: res.Secrets, TracesKept: res.TracesKept, KeysKept: res.KeysKept, SchedulesPaused: res.SchedulesPaused, SchedulesAlreadyPaused: res.SchedulesAlreadyPaused, ModuleFailures: moduleFailureViews(res.ModuleFailures), Complete: res.Complete})
	return nil
}

// ErasePartitionView is the erase's answer: Sessions are the partition's own
// sessions it purged and ImportedSessions the imports of its archives it purged
// with them (sessions in no partition of their own, found by their origin;
// absent when none); Secrets is what the secret
// plane destroyed (absent on a node with none); TracesKept the sessions
// whose spans and records the trace store did not erase (absent when
// none: `arbor admin session purge` of each finishes it); KeysKept the
// sessions whose per-actor ephemeral keys a purge could not name and did not
// remove (absent when none: nothing a second purge does removes them).
type ErasePartitionView struct {
	App       string   `json:"app"`
	Partition string   `json:"partition"`
	Sessions  []string `json:"sessions"`
	// ImportedSessions are the imports of the partition's archives it purged
	ImportedSessions []string            `json:"imported_sessions,omitempty"`
	Blobs            int                 `json:"blobs"`
	Secrets          *domain.ScopeErased `json:"secrets,omitempty"`
	TracesKept       []string            `json:"traces_kept,omitempty"`
	KeysKept         []string            `json:"keys_kept,omitempty"`
	// SchedulesPaused are the schedules of the app the erase paused
	// because they fire into the partition (absent when none): each stays
	// paused until the operator resumes it (`arbor schedule resume`).
	SchedulesPaused []usecase.PausedSchedule `json:"schedules_paused,omitempty"`
	// SchedulesAlreadyPaused are those that fire into the partition and
	// were paused before the erase (not its doing).
	SchedulesAlreadyPaused []usecase.PausedSchedule `json:"schedules_already_paused,omitempty"`
	// ModuleFailures are the purge-only calls to a module that failed for
	// a purged session, or that could not be confirmed (module "lifecycle")
	// (absent when none): each stays owed and the node's sweep makes it
	// again.
	ModuleFailures []ErasedModuleFailureView `json:"module_failures,omitempty"`
	// Complete is always present: true when every purge call succeeded,
	// false when any is in ModuleFailures (the answer is then no clean
	// success: `arbor admin partition erase` exits non-zero on it).
	Complete bool `json:"complete"`
}

// ErasedModuleFailureView is one module's failed purge call for one
// session of an erase.
type ErasedModuleFailureView struct {
	Session string `json:"session"`
	Module  string `json:"module"`
	Error   string `json:"error"`
}

func moduleFailureViews(fs []usecase.ErasedModuleFailure) []ErasedModuleFailureView {
	var out []ErasedModuleFailureView
	for _, f := range fs {
		out = append(out, ErasedModuleFailureView{Session: f.Session, Module: f.Module, Error: f.Error})
	}
	return out
}

// eraseParticipant is DELETE /v1/admin/apps/{app}/participants/{subject}/data:
// a person's data erased (usecase.EraseParticipant), as the caller; the
// answer says what the secret plane destroyed.
func (s *Server) eraseParticipant(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.EraseParticipant == nil {
		return domain.New("unavailable.participants", "this node does not erase participants")
	}
	res, err := s.deps.EraseParticipant.Do(r.Context(), usecase.EraseParticipantCmd{App: r.PathValue("app"), Subject: r.PathValue("subject")})
	if err != nil {
		return err
	}
	s.deps.Logger.InfoContext(r.Context(), "participant erased", slog.String(string(telemetry.KeyBundleApp), res.App),
		slog.Int("erase.secrets", res.Secrets.Secrets), slog.Bool("erase.key_destroyed", res.Secrets.KeyDestroyed),
		slog.String(string(telemetry.KeyIdentity), domain.IdentityFrom(r.Context()).Subject))
	writeJSON(w, http.StatusOK, EraseParticipantView{App: res.App, Subject: res.Subject, Secrets: res.Secrets})
	return nil
}

// EraseParticipantView is a participant's erase's answer.
type EraseParticipantView struct {
	App     string             `json:"app"`
	Subject string             `json:"subject"`
	Secrets domain.ScopeErased `json:"secrets"`
}

// partitionPostResponse is a post to a partition's answer: the session it
// reached (opened says the post opened it, and then the open's roots,
// token, creator and warnings are given) and the message.
type partitionPostResponse struct {
	SessionID     string               `json:"session_id"`
	Opened        bool                 `json:"opened"`
	App           string               `json:"app"`
	Release       string               `json:"release"`
	Revision      int                  `json:"revision,omitempty"`
	Ingress       string               `json:"ingress,omitempty"` // what the session came through (docs/2026-10-23-design-ingress.md §3.3)
	Partition     string               `json:"partition"`
	PartitionMode domain.PartitionMode `json:"partition_mode,omitempty"`
	Predecessor   string               `json:"predecessor,omitempty"` // the session it continues, when it is a successor (model.md §2.1)
	Roots         map[string]string    `json:"roots,omitempty"`
	Token         string               `json:"token,omitempty"`
	Participants  []participantJSON    `json:"participants,omitempty"`
	Warnings      []warningJSON        `json:"warnings,omitempty"`
	MessageID     string               `json:"message_id"`
	Seq           int64                `json:"seq"`
	AgentID       string               `json:"agent_id"`
	Repeated      bool                 `json:"repeated,omitempty"` // a keyed post the node had already stored
	// Joined is the participant the post seated: the caller had no seat in
	// the running session and the root's open rule admitted them (K-42.1),
	// in the shape the join route answers. Absent when they were already
	// there, or the post opened the session.
	Joined *participantJSON `json:"joined,omitempty"`
	// Instance is the row of an instanced root the post reached, by the
	// caller's key for the root's mode (agent_id is its id): created says
	// this post made it. Absent for a singleton root.
	Instance *partitionInstanceJSON `json:"instance,omitempty"`
}

type partitionInstanceJSON struct {
	Key     string `json:"key"`
	Created bool   `json:"created"`
}

// postToPartition is POST
// /v1/apps/{app}/ingress/{ingress}/partitions/{key}/roots/{root}/messages
// (model.md §2.1, the partition address; docs/2026-10-23-design-ingress.md §3.5; the
// root by its definition name, docs/2026-11-06-design-exposure.md D4): {kind?,
// payload} as a session message post has it, and, for when the post opens
// a session, the open's {params?, labels?, steps?}. The address is the path's: a
// body naming ingress or revision is req.invalid.params. 201 when it opened
// the session, 202 when it reached the running one.
func (s *Server) postToPartition(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.PostToPartition == nil {
		return domain.New("unavailable.partitions", "this node does not post to partitions")
	}
	if _, err := s.ingressOfKind(r.Context(), r.PathValue("app"), r.PathValue("ingress"), catalog.IngressHTTP); err != nil {
		return err
	}
	key, err := idempotencyKey(r)
	if err != nil {
		return err
	}
	var body struct {
		Kind    string            `json:"kind"`
		Payload json.RawMessage   `json:"payload"`
		Params  json.RawMessage   `json:"params"`
		Labels  map[string]string `json:"labels"`
		// Steps is the open's steps cap over the settings' (model.md §2.7):
		// {cap, grace}, as the session open's body takes it
		Steps    domain.StepsConfig `json:"steps"`
		Ingress  json.RawMessage    `json:"ingress"`
		Revision json.RawMessage    `json:"revision"`
	}
	if err := decodeJSON(w, r, &body, false); err != nil {
		return err
	}
	named := map[string]json.RawMessage{"ingress": body.Ingress, "revision": body.Revision}
	for _, f := range addressFields {
		if jsonPresent(named[f]) {
			return domain.Invalid("the path is the address: the body names no "+f,
				domain.FieldDetail(f, "address", "a post through an ingress names the ingress and the root in its path, and no revision"))
		}
	}
	if !jsonPresent(body.Payload) {
		return domain.Invalid("payload is required", domain.FieldDetail("payload", "required", "payload is required"))
	}
	if !jsonObject(body.Payload) {
		return domain.Invalid("payload must be an object", domain.FieldDetail("payload", "type.object", "payload must be a JSON object"))
	}
	if !jsonPresent(body.Params) {
		body.Params = nil
	} else if !jsonObject(body.Params) {
		return domain.Invalid("params must be an object", domain.FieldDetail("params", "type.object", "params must be a JSON object"))
	}
	span := trace.SpanFromContext(r.Context())
	if body.Kind != "" {
		span.SetAttributes(telemetry.KeyMessageKind.String(body.Kind))
	}
	res, err := s.deps.PostToPartition.Do(r.Context(), usecase.PostToPartitionCmd{
		App: r.PathValue("app"), Partition: r.PathValue("key"),
		Kind: domain.MessageKind(body.Kind), Payload: body.Payload, TraceContext: s.traceContext(r),
		Params: body.Params, Labels: body.Labels, Ingress: r.PathValue("ingress"), Root: r.PathValue("root"), Contract: strings.TrimSpace(r.Header.Get(ContractHeader)), Steps: body.Steps, Key: key,
	})
	if err != nil {
		return err
	}
	ses := res.Session
	span.SetAttributes(telemetry.Facets{SessionID: ses.ID, BundleRelease: ses.Release, BundleRevision: ses.Revision}.Attributes()...)
	span.SetAttributes(telemetry.KeyMessageSeq.Int64(res.Posted.Seq))
	out := partitionPostResponse{SessionID: ses.ID, Opened: res.Opened, App: ses.App, Release: ses.Release, Revision: ses.Revision,
		Ingress:   ses.Labels[domain.LabelIngress],
		Partition: ses.Partition, PartitionMode: ses.PartitionMode, Predecessor: ses.Predecessor, MessageID: res.Posted.MessageID, Seq: res.Posted.Seq, AgentID: res.AgentID, Repeated: res.Posted.Repeated}
	if res.Joined != nil {
		j := toParticipantJSON(*res.Joined)
		out.Joined = &j
	}
	if res.Instance != nil {
		out.Instance = &partitionInstanceJSON{Key: res.Instance.Key, Created: res.Instance.Created}
	}
	status := http.StatusAccepted
	if res.Open != nil {
		status = http.StatusCreated
		out.Roots, out.Token = res.Open.Roots, res.Open.Token
		out.Participants, out.Warnings = toParticipantsJSON(openerReads(r).ParticipantsRead(res.Open.Session.Participants)), toWarningsJSON(res.Open.Warnings)
		if out.Roots == nil {
			out.Roots = map[string]string{}
		}
	}
	writeJSON(w, status, out)
	return nil
}

// getPartition is GET /v1/apps/{app}/partitions/{key}: the partition's
// mode, its running session and its counts (usecase.PartitionState).
func (s *Server) getPartition(w http.ResponseWriter, r *http.Request, c domain.Caller) error {
	if s.deps.GetPartition == nil {
		return domain.New("unavailable.partitions", "this node does not read partitions")
	}
	st, err := s.deps.GetPartition.Do(r.Context(), c, r.PathValue("app"), r.PathValue("key"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, st)
	return nil
}
