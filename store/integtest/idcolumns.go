package integtest

// IDColumns is the hand-written list of the id columns of every Postgres
// schema (the kernel's, the catalog's, the directory's, the secret
// plane's, each module's) that no foreign key pairs with their key, each
// with the key it refers to (docs/read-write.md §4.6, "Every id column has
// its key's collation"). CheckIDCollations holds each to its key's
// collation; a column a foreign key pairs is derived and needs no entry
// (agent.session_id, message.to_agent, outbox_event.agent_id, …).
//
// Ids are compared byte by byte (COLLATE "C") in the kernel: session.id,
// agent.id, binding.id, ledger_blob.sha and the placement derived from a
// session's id. Every column that refers to one of them is "C" too.
func IDColumns() []IDColumn {
	const (
		sessionKey   = "session.id"
		agentKey     = "agent.id"
		placementKey = "session.placement"
		blobKey      = "ledger_blob.sha"
		appKey       = "catalog_build.app"
		partitionKey = "session.partition"
	)
	own := func(table, column, why string) IDColumn { return IDColumn{Table: table, Column: column, Why: why} }
	ref := func(table, column, key string) IDColumn { return IDColumn{Table: table, Column: column, Key: key} }
	return []IDColumn{
		// the kernel (store/postgres/sql/001_schema.sql)
		own("session", "id", "the session's key"),
		own("session", "external_id", "the caller's key of a session, unique per app; no other column holds it"),
		own("session", "placement", "the placement, derived from the session's id: the key every placement column refers to"),
		ref("session", "app", appKey),
		own("session", "partition", "the partition's key: every partition column refers to it"),
		ref("session", "origin_app", appKey),
		ref("session", "origin_partition", partitionKey),
		ref("partition_erasing", "partition", partitionKey),
		ref("lifecycle_call", "partition", partitionKey),
		ref("coding_workspace", "partition", partitionKey),
		ref("session", "entry_agent", agentKey),
		ref("session", "successor", sessionKey),
		ref("session", "predecessor", sessionKey),
		own("agent", "id", "the actor's key"),
		ref("agent", "placement", placementKey),
		own("agent", "principal_participant", "a participant's id, held in session.participants (jsonb), which no column keys"),
		own("message", "message_id", "a message's own id, unique per session (and a delivery's, domain.DeliveryID)"),
		ref("message", "from_agent", agentKey),
		ref("message", "placement", placementKey),
		ref("turn_step", "entries_ref", blobKey),
		ref("turn_step", "placement", placementKey),
		ref("agent_open_turn", "placement", placementKey),
		ref("ledger_event", "agent_id", agentKey),
		ref("ledger_event", "placement", placementKey),
		ref("outbox_event", "payload_ref", blobKey),
		ref("outbox_event", "placement", placementKey),
		own("ledger_blob", "sha", "the blob's key, the SHA-256 of its bytes in hex"),
		own("binding", "id", "the binding's key"),
		ref("binding", "source_actor", agentKey),
		ref("binding", "target_actor", agentKey),
		ref("binding", "target_stream", agentKey),
		ref("binding", "placement", placementKey),
		ref("write_end", "session_id", sessionKey),
		ref("write_end", "placement", placementKey),
		ref("actor_ledger", "agent_id", agentKey),
		ref("actor_ledger", "placement", placementKey),
		ref("lifecycle_call", "session_id", sessionKey),
		ref("lifecycle_call", "from_session", sessionKey),
		ref("lifecycle_call", "app", appKey),
		ref("lifecycle_call", "placement", placementKey),
		ref("partition_erasing", "app", appKey),
		// the kernel's references to the catalog, beyond the pattern
		ref("session", "build", "catalog_build.digest"),
		ref("session", "release_version", "catalog_release.version"),

		// the catalog (catalog/store/postgres/schema.sql): the app is the
		// app's name, its builds' key the first part of every catalog key
		own("catalog_build", "app", "the app's name; every app column refers to it"),
		own("catalog_build", "digest", "a build's key (with its app), domain.BundleHash in hex"),
		own("catalog_prompt", "id", "a prompt's key (with its app and version)"),
		own("catalog_release", "package_ref", "the release's npm package reference, a registry's, which no column keys"),
		ref("catalog_draft", "app", appKey),
		ref("catalog_ingress", "app", appKey),
		ref("catalog_ingress_log", "app", appKey),
		ref("catalog_label", "app", appKey),
		ref("catalog_prompt", "app", appKey),
		ref("catalog_settings", "app", appKey),
		ref("catalog_app_spend", "app", appKey),
		ref("catalog_app_spend_session", "app", appKey),
		ref("catalog_app_spend_session", "session", sessionKey),
		ref("catalog_app_spend_hour", "app", appKey),
		ref("catalog_app_spend_hour", "session", sessionKey),

		// the directory (directory/store/postgres/schema.sql)
		own("directory_identity", "subject", "a managed identity's key"),

		// the secret plane (secrets/store/postgres/schema.sql)
		ref("secret_record", "app", appKey),
		own("secret_record", "key_id", "the wrapping key's name, a record of kind key that (scope, kind, name) keys"),
		own("secret_record", "prev_key_id", "the wrapping key's name before a rotation, as key_id"),

		// the artifacts module
		ref("artifacts_version", "app", appKey),
		ref("artifacts_version", "session_id", sessionKey),
		ref("artifacts_version", "placement", placementKey),
		own("artifacts_version", "call_id", "a tool call's id, which no column keys"),

		// the memory module
		ref("memory_note", "app", appKey),
		ref("memory_note", "partition_id", partitionKey),
		ref("memory_note", "session_id", sessionKey),
		ref("memory_note", "placement", placementKey),
		own("memory_note", "call_id", "a tool call's id, which no column keys"),
		ref("memory_note_revision", "app", appKey),
		ref("memory_note_revision", "session_id", sessionKey),
		ref("memory_note_revision", "placement", placementKey),
		own("memory_note_revision", "call_id", "a tool call's id, which no column keys"),
		ref("memory_call", "app", appKey),
		ref("memory_call", "session_id", sessionKey),
		ref("memory_call", "placement", placementKey),
		own("memory_call", "call_id", "a tool call's id, which no column keys"),
		own("memory_call", "digest", "a hash of the request a call made (memory.Call.Digest), which no column keys"),

		// the connections module
		own("connections_state", "id", "an authorize flow's key, its state's digest"),
		ref("connections_state", "app", appKey),
		ref("connections_state", "session", sessionKey),
		ref("connections_status", "app", appKey),
		ref("connections_wait", "app", appKey),
		ref("connections_wait", "session", sessionKey),
		ref("connections_wait", "agent", agentKey),
		own("connections_wait", "call_id", "a tool call's id, which no column keys"),

		// the schedules module
		ref("schedules_run", "app", appKey),
		ref("schedules_run", "last_session", sessionKey),
		ref("schedules_firing", "app", appKey),
		ref("schedules_firing", "session", sessionKey),

		// the outbound module
		ref("outbound_cursor", "app", appKey),
		ref("outbound_cursor", "session_id", sessionKey),
		ref("outbound_cursor", "placement", placementKey),
		own("outbound_cursor", "agent", "the exposed root it follows, by its definition's name, which no column keys"),
		ref("outbound_cursor", "actor", agentKey),
		ref("outbound_attempt", "session_id", sessionKey),
		ref("outbound_attempt", "placement", placementKey),

		// the quality module
		own("quality_case", "id", "a case's key (with its app)"),
		ref("quality_case", "app", appKey),
		ref("quality_case", "origin_session", sessionKey),
		ref("quality_case", "origin_app", appKey),
		ref("quality_case", "origin_partition", partitionKey),
		ref("quality_run", "probe_origin_app", appKey),
		ref("quality_run", "probe_origin_partition", partitionKey),
		ref("quality_grade", "partition", partitionKey),
		ref("quality_match", "partition", partitionKey),
		ref("quality_follow", "partition", partitionKey),
		ref("quality_case", "experiment", "quality_experiment.id"),
		ref("quality_case", "benchmark", "quality_benchmark.name"),
		ref("quality_benchmark", "app", appKey),
		own("quality_experiment", "id", "an experiment's key (with its app)"),
		ref("quality_experiment", "app", appKey),
		own("quality_run", "id", "a run's key"),
		ref("quality_run", "app", appKey),
		own("quality_run", "owner_id", "its owner's id: an experiment's id or a benchmark's name, by owner_kind"),
		ref("quality_run", "probe_session", sessionKey),
		ref("quality_replay", "run", "quality_run.id"),
		ref("quality_replay", "case_id", "quality_case.id"),
		ref("quality_eval", "app", appKey),
		ref("quality_grade", "app", appKey),
		ref("quality_grade", "eval", "quality_eval.name"),
		ref("quality_grade", "session", sessionKey),
		ref("quality_grade", "run", "quality_run.id"),
		own("quality_monitor", "id", "a monitor's key (with its app)"),
		ref("quality_monitor", "app", appKey),
		ref("quality_follow", "session", sessionKey),
		ref("quality_follow", "app", appKey),
		{Table: "quality_match", Column: "app", Key: appKey, Exempt: "\"C\" today; the app's key is the database's default, and changing it would change ClaimDue's order (due_at, app, mkey) away from the memory and SQLite stores' byte order: left for the coordinator (docs/read-write.md §4.6)"},
		ref("quality_match", "monitor", "quality_monitor.id"),
		ref("quality_match", "eval", "quality_eval.name"),
		ref("quality_match", "session", sessionKey),
		ref("quality_counts", "app", appKey),
		ref("quality_counts", "monitor", "quality_monitor.id"),

		// the coding module (module/coding/store/postgres/schema.sql)
		ref("coding_workspace", "actor", agentKey),
		ref("coding_workspace", "session", sessionKey),
		{Table: "coding_workspace", Column: "app", Key: appKey},
		{Table: "coding_workspace", Column: "host_id", Why: "a remote host's handle at its provisioner, which no column keys"},
		ref("coding_approval", "session", sessionKey),
		{Table: "coding_environment", Column: "id", Why: "the environment's own id, which no column keys"},
		{Table: "coding_wait", Column: "id", Why: "a wait's key"},
		ref("coding_wait", "actor", agentKey),
		ref("coding_wait", "session", sessionKey),
		ref("coding_wait", "agent", agentKey),
		{Table: "coding_wait", Column: "call_id", Why: "a tool call's id, which no column keys"},
		ref("coding_call", "actor", agentKey),
		ref("coding_call", "session", sessionKey),
		{Table: "coding_call", Column: "call_id", Why: "a tool call's id, which no column keys"},
		ref("coding_owed_destroy", "actor", agentKey),
		ref("coding_owed_destroy", "session", sessionKey),
	}
}
