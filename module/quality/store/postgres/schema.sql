-- The quality module's own tables, beside the kernel's in the node's
-- database. Idempotent: applied by New on every open. Each row holds its
-- entity whole as JSON text (doc, the wire form, kept byte for byte), beside
-- the columns it is found and listed by. Times are unix nanoseconds, UTC, so
-- the order is the one the entities' own times give.

-- A case: never changed once written but for its holdout; one owner (an
-- experiment or a benchmark); prefix is the digest of the archive
-- file it starts from ('' a fresh start), origin_session and origin_at
-- where that file was cut.
CREATE TABLE IF NOT EXISTS quality_case (
    app            TEXT   NOT NULL,
    id             TEXT   NOT NULL,
    experiment     TEXT   NOT NULL DEFAULT '',
    benchmark      TEXT   NOT NULL DEFAULT '',
    prefix         TEXT   NOT NULL DEFAULT '',
    origin_session TEXT   COLLATE "C" NOT NULL DEFAULT '',
    origin_at      BIGINT NOT NULL DEFAULT 0,
    origin_app     TEXT   NOT NULL DEFAULT '',
    origin_partition TEXT COLLATE "C" NOT NULL DEFAULT '',
    created_at     BIGINT NOT NULL,
    doc            TEXT   NOT NULL,
    PRIMARY KEY (app, id)
);

CREATE INDEX IF NOT EXISTS quality_case_prefix ON quality_case (app, prefix);
CREATE INDEX IF NOT EXISTS quality_case_owner ON quality_case (app, experiment, benchmark);
CREATE INDEX IF NOT EXISTS quality_case_origin ON quality_case (app, origin_session, origin_at);
-- the partition's erase finds the cases holding its content, in whichever app
-- they live (a fresh start, with no prefix, holds none)
CREATE INDEX IF NOT EXISTS quality_case_partition ON quality_case (origin_app, origin_partition) WHERE prefix <> '';

-- A benchmark: the standing owner of cases (its cases name it), written
-- whole.
CREATE TABLE IF NOT EXISTS quality_benchmark (
    app        TEXT   NOT NULL,
    name       TEXT   NOT NULL,
    updated_at BIGINT NOT NULL,
    doc        TEXT   NOT NULL,
    PRIMARY KEY (app, name)
);

-- An experiment: its candidates inside its doc; rev counts its writes (a
-- write names the one it read).
CREATE TABLE IF NOT EXISTS quality_experiment (
    app        TEXT   NOT NULL,
    id         TEXT   NOT NULL,
    status     TEXT   NOT NULL,
    rev        INT    NOT NULL,
    created_at BIGINT NOT NULL,
    doc        TEXT   NOT NULL,
    PRIMARY KEY (app, id)
);

CREATE INDEX IF NOT EXISTS quality_experiment_app ON quality_experiment (app, created_at);

-- A run: its status and its owner (kind: probe, experiment or benchmark;
-- id) columns, for the listing's filters.
CREATE TABLE IF NOT EXISTS quality_run (
    id         TEXT    NOT NULL PRIMARY KEY,
    app        TEXT    NOT NULL,
    status     TEXT    NOT NULL,
    owner_kind TEXT    NOT NULL,
    owner_id   TEXT    NOT NULL,
    probe_session TEXT COLLATE "C" NOT NULL DEFAULT '',
    probe_origin_app TEXT NOT NULL DEFAULT '',
    probe_origin_partition TEXT COLLATE "C" NOT NULL DEFAULT '',
    created_at BIGINT  NOT NULL,
    doc        TEXT    NOT NULL
);

CREATE INDEX IF NOT EXISTS quality_run_app ON quality_run (app, created_at);
CREATE INDEX IF NOT EXISTS quality_run_owner ON quality_run (app, owner_kind, owner_id);
-- a probe is found by the session it probes (a purge of the session) and by
-- the origin of that session (the partition's erase), without reading the
-- app's runs
CREATE INDEX IF NOT EXISTS quality_run_probe_session ON quality_run (app, probe_session) WHERE probe_session <> '';
CREATE INDEX IF NOT EXISTS quality_run_probe_origin ON quality_run (probe_origin_app, probe_origin_partition) WHERE probe_origin_partition <> '';

-- A replay: one per cell of a run.
CREATE TABLE IF NOT EXISTS quality_replay (
    run     TEXT   NOT NULL,
    case_id TEXT   NOT NULL,
    arm     TEXT   NOT NULL,
    at      BIGINT NOT NULL,
    doc     TEXT   NOT NULL,
    PRIMARY KEY (run, case_id, arm)
);

-- An eval: one row per version, never changed once written.
CREATE TABLE IF NOT EXISTS quality_eval (
    app        TEXT   NOT NULL,
    name       TEXT   NOT NULL,
    version    INT    NOT NULL,
    created_at BIGINT NOT NULL,
    doc        TEXT   NOT NULL,
    PRIMARY KEY (app, name, version)
);

-- A grade: one per moment an eval's version graded (gkey: the session,
-- the version and the slice's start, quality.Grade.Key), listed newest first
-- by when the moment ended.
CREATE TABLE IF NOT EXISTS quality_grade (
    app        TEXT   NOT NULL,
    eval       TEXT   NOT NULL,
    version    INT    NOT NULL,
    session    TEXT   COLLATE "C" NOT NULL,
    partition  TEXT   COLLATE "C" NOT NULL DEFAULT '',
    run        TEXT   NOT NULL DEFAULT '',
    gkey       TEXT   COLLATE "C" NOT NULL,
    matched_at BIGINT NOT NULL,
    doc        TEXT   NOT NULL,
    PRIMARY KEY (app, eval, gkey)
);

CREATE INDEX IF NOT EXISTS quality_grade_matched ON quality_grade (app, eval, matched_at, gkey);
CREATE INDEX IF NOT EXISTS quality_grade_partition ON quality_grade (app, partition);
CREATE INDEX IF NOT EXISTS quality_grade_session ON quality_grade (app, session);

-- A monitor: standing rules for which sessions' moments are graded, written whole.
CREATE TABLE IF NOT EXISTS quality_monitor (
    app TEXT NOT NULL,
    id  TEXT COLLATE "C" NOT NULL,
    doc TEXT NOT NULL,
    PRIMARY KEY (app, id)
);

-- A follow: the cursor of one session's stream, leased to a node.
CREATE TABLE IF NOT EXISTS quality_follow (
    session     TEXT    COLLATE "C" NOT NULL PRIMARY KEY,
    app         TEXT    NOT NULL,
    partition   TEXT    COLLATE "C" NOT NULL DEFAULT '',
    done        BOOLEAN NOT NULL DEFAULT FALSE,
    owner       TEXT    NOT NULL DEFAULT '',
    lease_until BIGINT  NOT NULL DEFAULT 0,
    created_at  BIGINT  NOT NULL,
    doc         TEXT    NOT NULL
);

CREATE INDEX IF NOT EXISTS quality_follow_claim ON quality_follow (done, created_at, session);
CREATE INDEX IF NOT EXISTS quality_follow_partition ON quality_follow (app, partition);

-- A match: a moment a monitor's filter admitted (mkey: Match.Key), due when
-- its trigger is delayed; leased while a node grades it.
CREATE TABLE IF NOT EXISTS quality_match (
    app         TEXT   COLLATE "C" NOT NULL,
    mkey        TEXT   COLLATE "C" NOT NULL,
    monitor     TEXT   COLLATE "C" NOT NULL,
    eval        TEXT   NOT NULL,
    session     TEXT   COLLATE "C" NOT NULL,
    partition   TEXT   COLLATE "C" NOT NULL DEFAULT '',
    status      TEXT   NOT NULL,
    matched_at  BIGINT NOT NULL,
    due_at      BIGINT,
    owner       TEXT   NOT NULL DEFAULT '',
    lease_until BIGINT NOT NULL DEFAULT 0,
    doc         TEXT   NOT NULL,
    PRIMARY KEY (app, mkey)
);

CREATE INDEX IF NOT EXISTS quality_match_listing ON quality_match (app, matched_at, mkey);
CREATE INDEX IF NOT EXISTS quality_match_partition ON quality_match (app, partition);
CREATE INDEX IF NOT EXISTS quality_match_session ON quality_match (app, session);
CREATE INDEX IF NOT EXISTS quality_match_due ON quality_match (status, due_at);

-- The hourly counters of a monitor: what its grades cannot say (the
-- matches found, those sampled out, clipped, made due); what it graded and
-- spent are its grades, by their source.
CREATE TABLE IF NOT EXISTS quality_counts (
    app          TEXT   NOT NULL,
    monitor      TEXT   COLLATE "C" NOT NULL,
    hour         BIGINT NOT NULL,
    matched      BIGINT NOT NULL DEFAULT 0,
    clipped      BIGINT NOT NULL DEFAULT 0,
    sampled_out  BIGINT NOT NULL DEFAULT 0,
    due          BIGINT NOT NULL DEFAULT 0,
    PRIMARY KEY (app, monitor, hour)
);
