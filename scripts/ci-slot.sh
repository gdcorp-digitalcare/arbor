#!/usr/bin/env bash
# One of the hyperv VM's slots for a Cloudflare-pool suite (devops, conductor's word, 2026-11-29).
#
#   scripts/ci-slot.sh start [WAIT_MINUTES] [shared]   take a slot and hold it for the rest of the job
#   scripts/ci-slot.sh end                    let it go (optional: the job's end lets it go too)
#
# Why: the VM's five runners (hyperv-i9-1 to i9-5) are one machine of 16 CPUs, and four suites on the
# vitest pool for Workers at once (workerd and its Node side) ran it at a load of 26 to 34: every suite
# then lost connections ("Network connection lost") and failed tests, and Circles' workers timed out on
# "resolveId". One or two at once never did (arbor docs/flakes.md, devops's probe of 2026-11-29). So
# at most SLOTS such suites run at once on the VM, whichever repository they come from: loaapp/circles,
# loaapp/loa-edge-services, and arbor's nightly heavy legs. This file is copied as it is into each
# repository that takes a slot; the slots are the same files in the runners' one shared home.
#
# How (the heavy lane's way, arbor .github/actions/heavy-lane): a process of the job's own takes a
# slot's flock and holds it while the job's Runner.Worker lives, six hours at most, so no slot outlives
# its job and none is ever cleared by hand; a restart of the VM clears them all. A job that cannot get
# a slot in WAIT_MINUTES (default 20) fails, naming who holds each slot, and exits 75. Off the hyperv
# VM (an AWS instance, a laptop) it does nothing.
#
# `shared` is for the legs of one scheduled workflow measured to fit on the VM together (arbor's
# nightly Stress legs, which share its heavy lane already): they hold slot 1 together, so a whole
# night counts as one suite and every other repository always keeps the rest. Any other job takes a
# slot of its own, slot 1 among them when no night holds it.
set -euo pipefail

SLOTS="${CI_SLOTS:-2}"
dir="${CI_SLOT_DIR:-$HOME}"
pidfile="${RUNNER_TEMP:?RUNNER_TEMP is not set: this runs in a GitHub Actions job}/ci-slot.pid"
held="$RUNNER_TEMP/ci-slot.held"

holders() {
	local n
	local n f
	for n in $(seq 1 "$SLOTS"); do
		f="$dir/.loa-ci-workerd-slot-$n.lock"
		# a slot whose lock can be taken this moment is free, whatever name its last holder left
		if (exec 8>> "$f" && flock -n 8); then
			printf 'slot %s: free\n' "$n"
		else
			printf 'slot %s: %s\n' "$n" "$(cat "$f.holder" 2> /dev/null || echo 'held, by a job that wrote no name')"
		fi
	done
}

case "${1:-}" in
start)
	wait_minutes="${2:-20}" mode="${3:-}"
	case "${RUNNER_NAME:-}" in
	hyperv-*) ;;
	*) echo "ci-slot: not the hyperv VM (${RUNNER_NAME:-no runner}), nothing to wait for"; exit 0 ;;
	esac
	command -v flock > /dev/null || { echo "::error title=ci-slot: no flock on ${RUNNER_NAME}::the VM's suites cannot be kept to ${SLOTS} at once without it (util-linux)"; exit 1; }
	rm -f "$held" "$pidfile"
	# the job's worker: the nearest ancestor that is the runner's Runner.Worker, which lives exactly
	# as long as this job
	worker="" p=$$
	while [ "$p" -gt 1 ]; do
		if [ "$(cat "/proc/$p/comm" 2> /dev/null)" = "Runner.Worker" ]; then worker=$p; break; fi
		p="$(awk '{print $4}' "/proc/$p/stat" 2> /dev/null || echo 1)"
	done
	[ -n "$worker" ] || { echo "::error title=ci-slot: no Runner.Worker above this step on ${RUNNER_NAME}::a slot's holder would not know when the job ends, so none is taken"; exit 1; }
	who="${RUNNER_NAME} ${GITHUB_REPOSITORY:-?} run ${GITHUB_RUN_ID:-?} job ${GITHUB_JOB:-?}"
	how=-x first=1 last="$SLOTS"
	if [ "$mode" = shared ]; then how=-s last=1 who="$who (shared)"; fi
	# The holder tries each slot in turn until one is free, says which, and holds it while the worker
	# lives; its sleeps do not carry the lock (9>&-).
	nohup bash -c '
		dir=$1 first=$2 last=$3 held=$4 who=$5 worker=$6 how=$7
		while kill -0 "$worker" 2> /dev/null; do
			for n in $(seq "$first" "$last"); do
				f="$dir/.loa-ci-workerd-slot-$n.lock"
				exec 9>> "$f"
				if flock -n "$how" 9; then
					echo "$who, since $(date -u +%FT%TZ)" > "$f.holder"
					echo "$n" > "$held"
					i=0
					while kill -0 "$worker" 2> /dev/null && [ "$i" -lt 4320 ]; do sleep 5 9>&-; i=$((i + 1)); done
					exit 0
				fi
				exec 9>&-
			done
			sleep 3
		done' ci-slot "$dir" "$first" "$last" "$held" "$who" "$worker" "$how" > /dev/null 2>&1 &
	echo $! > "$pidfile"
	start=$(date +%s) said=""
	until [ -s "$held" ]; do
		waited=$(($(date +%s) - start))
		if [ -z "$said" ] && [ "$waited" -ge 5 ]; then
			echo "ci-slot: waiting for one of the VM's ${SLOTS} slots; now"; holders | sed 's/^/  /'
			said=1
		fi
		if [ "$waited" -ge $((wait_minutes * 60)) ]; then
			kill "$(cat "$pidfile")" 2> /dev/null || true
			echo "::error title=ci-slot: no slot in ${wait_minutes} minutes on ${RUNNER_NAME}::$(holders | tr '\n' ';') Nothing of this job's suite ran; the VM takes ${SLOTS} Cloudflare-pool suites at once."
			exit 75
		fi
		kill -0 "$(cat "$pidfile")" 2> /dev/null || { echo "::error title=ci-slot: the slot's holder ended before it had a slot on ${RUNNER_NAME}::nothing of this job's suite ran"; exit 1; }
		sleep 2
	done
	line="ci-slot: ${RUNNER_NAME} has slot $(cat "$held") of ${SLOTS} after $(($(date +%s) - start)) s of waiting"
	echo "$line"
	if [ -n "${GITHUB_STEP_SUMMARY:-}" ]; then echo "$line" >> "$GITHUB_STEP_SUMMARY"; fi
	;;
end)
	pid="$(cat "$pidfile" 2> /dev/null || true)"
	if [ -n "$pid" ]; then
		kill "$pid" 2> /dev/null && echo "ci-slot: let go of slot $(cat "$held" 2> /dev/null || echo '?')" || echo "ci-slot: its holder had already ended"
		rm -f "$pidfile" "$held"
	else
		echo "ci-slot: none was held by this job"
	fi
	;;
*)
	echo "usage: ci-slot.sh start [WAIT_MINUTES] | end" >&2
	exit 2
	;;
esac
