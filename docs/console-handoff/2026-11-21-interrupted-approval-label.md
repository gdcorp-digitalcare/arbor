# 2026-11-21: an interrupted call's approval reads as one (`HeldCall.Interrupted`)

For `ui`. A call in flight at a crash whose tool says `ask` is held for approval before it runs again (`docs/model.md` §3.1
"Resume"). The console shows it as any approval, so an operator approving it cannot tell they are approving a rerun of a
call that may already have completed. The held call says so on the wire: `interrupted: true` on the held call
(`domain.HeldCall.Interrupted`, `domain/held.go`), with the prompt `domain.InterruptedPrompt` as its reason. Its answers
are three: approve (it runs again under the same call id and idempotency key), deny (it is not run; the model reads its
outcome unknown), or a result (it had already completed; the model reads that result).

**Asked**
- Label an approval with `interrupted: true` as a rerun of an interrupted call, with words saying it may already have
  completed, and offer its third answer, a result, beside approve and deny.

**Not changed.** No field, no route; the wire has carried `interrupted` since the setting was built (2026-11-13).
