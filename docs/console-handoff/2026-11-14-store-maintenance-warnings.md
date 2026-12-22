# 2026-11-14: two live node warnings, `store_autovacuum_off` and `store_never_analyzed` (`store_maintenance.go`, `domain/fleet.go`, `store/postgres/maintenance.go`)

A node on Postgres now says when its database is not maintained (`docs/read-write.md` §4.6). Nothing moved; two new
live warning codes appear on the reflection's `warnings` (`GET /v1/admin/nodes`) and on `/healthz`'s operator view,
beside `identity_issuer_unreachable` and `fleet_key_unavailable`. A node on SQLite or the memory store never raises
them. The node reads its store's account in the background once it runs (never in the boot: a node starts with
neither raised, and a warning appears when that first read returns) and every five minutes, so a warning appears or
goes within five minutes of the change; each keeps the `since` of the read that first raised it while its words change.

- `store_autovacuum_off`: the server's autovacuum is off or it collects no statistics, with the words "Postgres
  autovacuum is off (or statistics are not collected). Table statistics are not refreshed, so a connection can keep
  a plan made when a table was small for as long as it lives, up to an hour, and reads slow down as the tables grow.
  Turn autovacuum on, or run ANALYZE on a schedule."; or tables of the node's schema have autovacuum disabled by
  storage parameter, with the words "Autovacuum is disabled on N tables by storage parameter: <names>. Their
  statistics are not refreshed, so a connection can keep a plan made when one of them was small for as long as the
  connection lives, up to an hour, and reads of them slow down as they grow. Reset autovacuum_enabled on them (ALTER
  TABLE … RESET (autovacuum_enabled)), or run ANALYZE on them on a schedule." (one table: "on 1 table …: <name>. Its
  statistics …", in the singular). When both hold it is one warning whose reason is the first words, a space, then
  the second.
- `store_never_analyzed`: "N tables have grown past a page and were never analyzed: <names>. Plans for them are made
  without statistics. Run ANALYZE, and check that autovacuum reaches this database." (one table: "1 table has grown
  past a page and was never analyzed: <name>. Plans for it …"). Raised only for tables found on two reads in a row,
  so not in a new database's first minutes.

Names are capped at five in a reason, then "and N more"; the reason is the whole account (no separate list field):
show it as it is.

```json
{"status": "ok", "warnings": [
  {"code": "store_autovacuum_off", "since": "2026-11-13T06:40:25Z",
   "reason": "Autovacuum is disabled on 7 tables by storage parameter: agent, binding, inbox, ledger, outbox and 2 more. Their statistics are not refreshed, so a connection can keep a plan made when one of them was small for as long as the connection lives, up to an hour, and reads of them slow down as they grow. Reset autovacuum_enabled on them (ALTER TABLE … RESET (autovacuum_enabled)), or run ANALYZE on them on a schedule."},
  {"code": "store_never_analyzed", "since": "2026-11-13T06:45:25Z",
   "reason": "1 table has grown past a page and was never analyzed: outbox. Plans for it are made without statistics. Run ANALYZE, and check that autovacuum reaches this database."}]}
```
