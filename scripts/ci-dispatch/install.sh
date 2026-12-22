#!/bin/bash
# Install the hyperv host's timer that starts main's whole CI suite on time.
# The owner runs it on the host, once, with sudo, from a checkout:
#
#   sudo scripts/ci-dispatch/install.sh            asks for the token on the terminal
#   sudo scripts/ci-dispatch/install.sh --check    what is installed, and when it fires next
#
# The token: a fine-grained personal access token, resource owner loaapp,
# repository loaapp/arbor only, repository permission Actions: read and write
# (Metadata: read comes with it), nothing else. It is kept at
# /etc/loa-ci-dispatch/token, root's, mode 0600, and handed to the service as
# a systemd credential; it is never printed.
set -euo pipefail

[ "$(id -u)" = 0 ] || { echo "run with sudo" >&2; exit 1; }
here="$(cd "$(dirname "$0")" && pwd)"

if [ "${1:-}" = --check ]; then
  ls -l /etc/loa-ci-dispatch/token /usr/local/lib/loa-ci-dispatch/dispatch.sh
  systemctl list-timers loa-ci-dispatch.timer --no-pager
  journalctl -u loa-ci-dispatch.service -n 5 --no-pager || true
  exit 0
fi

install -d -m 0700 /etc/loa-ci-dispatch
if [ ! -s /etc/loa-ci-dispatch/token ]; then
  read -r -s -p "token for loaapp/arbor (Actions: read and write): " token; echo
  [ -n "$token" ] || { echo "no token given" >&2; exit 1; }
  (umask 077; printf '%s\n' "$token" > /etc/loa-ci-dispatch/token)
  unset token
fi
chmod 0600 /etc/loa-ci-dispatch/token

install -d -m 0755 /usr/local/lib/loa-ci-dispatch
install -m 0755 "$here/dispatch.sh" /usr/local/lib/loa-ci-dispatch/dispatch.sh
install -m 0644 "$here/loa-ci-dispatch.service" "$here/loa-ci-dispatch.timer" /etc/systemd/system/
systemctl daemon-reload
systemctl enable --now loa-ci-dispatch.timer
systemctl list-timers loa-ci-dispatch.timer --no-pager
echo "installed. To prove the token now (starts one full run): sudo systemctl start loa-ci-dispatch.service"
