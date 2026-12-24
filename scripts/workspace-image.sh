#!/bin/bash
# Builds the Workspace host image the Docker backend runs (--coding-docker-image), from the
# Workspace version this binary links, and writes the seccomp profile that image runs under
# (--coding-docker-seccomp). The image is built here, from source, and never pulled from a
# registry: what runs a workspace's commands is not an image someone else made.
#
#   scripts/workspace-image.sh [IMAGE_TAG]
#
#   IMAGE_TAG        the tag to build (default arbor-workspace:<version>)
#   WORKSPACE_SRC    a checkout of the Workspace repository at exactly the linked version's tag,
#                    in place of the module cache's copy of it (a dirty tree, or a tree at any other
#                    commit, is refused)
#   PROFILE_OUT      where the profile is written (default ~/.arbor/workspace-image/<version>/bwrap-seccomp.json)
#
# What it changes of the Workspace repository's own deploy/docker, and nothing else:
#   - the daemon is stamped with the version it was built from (the Dockerfile's build arguments
#     WORKSPACE_VERSION, WORKSPACE_COMMIT and WORKSPACE_DATE, which the Workspace Dockerfile requires),
#     which the node compares with the version it links at every host's start (a daemon built without it
#     says "dev" and is refused); the script then asks the built daemon what it reports and refuses an
#     image that is not the linked version;
#   - the daemon's configuration says shell.caller_env: true, so that a workspace's coding.env
#     reaches its commands (per command, in the call's _meta; the image's owner decides this, a
#     setup spec cannot). Without it a workspace whose environment sets coding.env gets refusals.
#
# It needs a Docker daemon, and the network once: the base images (golang, ubuntu) and the
# packages the image installs (git, bubblewrap) come from their registries; the second build is
# cached. It runs nothing else on this machine and starts no container.
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
cd "$root"

version=$(go list -m -f '{{.Version}}' github.com/loaapp/workspace)
case "$version" in
  v[0-9]*.[0-9]*.[0-9]*) ;;
  *) echo "workspace-image: go.mod pins github.com/loaapp/workspace at '$version', which is no release; the image is built from a release" >&2; exit 1 ;;
esac
if [[ "$version" == *-* ]]; then
  echo "workspace-image: go.mod pins a pre-release ($version); the image is built from a release" >&2; exit 1
fi

commit=unknown
date=$(go list -m -f '{{.Time}}' github.com/loaapp/workspace | cut -c1-10)
if [ -n "${WORKSPACE_SRC:-}" ]; then
  src=$WORKSPACE_SRC
  tag_at=$(git -C "$src" describe --tags --exact-match HEAD 2>/dev/null || true)
  if [ "$tag_at" != "$version" ]; then
    echo "workspace-image: $src is at '${tag_at:-no tag}', and this binary links $version: check out $version" >&2; exit 1
  fi
  if [ -n "$(git -C "$src" status --porcelain)" ]; then
    echo "workspace-image: $src has changes of its own; the image is built from the tag, as it is" >&2; exit 1
  fi
  commit=$(git -C "$src" rev-parse --short=12 HEAD)
  date=$(git -C "$src" log -1 --format=%cs HEAD)
else
  src=$(go list -m -f '{{.Dir}}' github.com/loaapp/workspace)
fi
[ -f "$src/deploy/docker/Dockerfile" ] || { echo "workspace-image: $src has no deploy/docker/Dockerfile" >&2; exit 1; }

image=${1:-arbor-workspace:$version}
profile=${PROFILE_OUT:-$HOME/.arbor/workspace-image/$version/bwrap-seccomp.json}

ctx=$(mktemp -d "${TMPDIR:-/tmp}/workspace-image.XXXXXX")
trap 'chmod -R u+w "$ctx" 2>/dev/null; rm -rf "$ctx"' EXIT
cp -R "$src"/. "$ctx"
chmod -R u+w "$ctx"
rm -rf "$ctx/.git"

dockerfile=$ctx/deploy/docker/Dockerfile.arbor
awk '{ print } /^COPY --chmod=0644 deploy\/docker\/workspace.setup.yaml/ { print "RUN printf \047shell:\\n  caller_env: true\\n\047 >> /etc/workspace/workspace.setup.yaml" }' "$ctx/deploy/docker/Dockerfile" > "$dockerfile"
grep -q '^ARG WORKSPACE_VERSION' "$dockerfile" || { echo "workspace-image: the Workspace Dockerfile no longer takes its version as build arguments (WORKSPACE_VERSION, WORKSPACE_COMMIT, WORKSPACE_DATE); update the script" >&2; exit 1; }
grep -q 'caller_env: true' "$dockerfile" || { echo "workspace-image: the Workspace Dockerfile no longer copies its setup configuration where this script appends to it; update the script" >&2; exit 1; }
if grep -q '^shell:' "$ctx/deploy/docker/workspace.setup.yaml"; then
  echo "workspace-image: the setup configuration has a shell: section already; update the script to merge into it" >&2; exit 1
fi

# what an earlier run of the Docker end-to-end test left when it was killed before its cleanup (it labels
# its containers and volumes with a scope that starts e2e-, and its derived images run.loa.arbor.e2e)
for id in $(docker images -q --filter label=run.loa.arbor.e2e); do docker rmi -f "$id" >/dev/null 2>&1 || true; done
for c in $(docker ps -a --filter label=run.loa.arbor.scope --format '{{.Names}} {{.Label "run.loa.arbor.scope"}}' | awk '$2 ~ /^e2e-/ {print $1}'); do docker rm -f "$c" >/dev/null 2>&1 || true; done
for v in $(docker volume ls --filter label=run.loa.arbor.scope --format '{{.Name}} {{.Label "run.loa.arbor.scope"}}' | awk '$2 ~ /^e2e-/ {print $1}'); do docker volume rm -f "$v" >/dev/null 2>&1 || true; done

docker build --label "run.loa.arbor.workspace-version=$version" \
  --build-arg "WORKSPACE_VERSION=$version" --build-arg "WORKSPACE_COMMIT=$commit" --build-arg "WORKSPACE_DATE=$date" \
  -t "$image" -f "$dockerfile" "$ctx"

# what the built daemon says of itself must be the version this binary links: a node refuses any other
reported=$(docker run --rm --entrypoint /usr/local/bin/workspace "$image" --version 2>&1 || true)
case "$reported" in
  *"workspace version $version "*|*"workspace version $version") ;;
  *) echo "workspace-image: the image's daemon says '$reported', and this binary links $version" >&2; exit 1 ;;
esac

mkdir -p "$(dirname "$profile")"
cp "$ctx/deploy/docker/bwrap-seccomp.json" "$profile"

echo
echo "image:   $image  (Workspace $version)"
echo "daemon:  $reported"
echo "profile: $profile"
echo
echo "run a node with:"
echo "  --coding-docker-image $image --coding-docker-seccomp $profile --master-key-ref <the environment's root key>"
echo "and set coding.workspace.provisioner to docker in the environment's settings."
echo "the Docker tests read ARBOR_WORKSPACE_IMAGE=$image and ARBOR_WORKSPACE_DOCKER_DIR=$(dirname "$profile")"
