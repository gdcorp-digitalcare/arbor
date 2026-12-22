# Workspaces in Docker: running the backend

A workspace is a clone of a repository that an agent works in. By default it is on the node's own disk. An environment can instead put its workspaces on a **host**: a container, on the machine the node runs on, running the Workspace daemon from an image the operator built, one workspace to a container. This page is for the person who runs the node. What an agent sees, and what differs from a local workspace, is in `docs/model.md` ("Coding"); the design is `docs/2026-12-15-design-remote-workspaces.md`.

Nothing here is on by default. A node given no `--coding-docker-image` has no Docker backend, builds nothing of this, and every workspace is local.

## What it needs

- **Docker on the node's own machine**, reached the way the `docker` command reaches it (`DOCKER_HOST`, else the default socket). A daemon that is not this machine's is refused when the node starts (a unix socket, or TCP on a loopback address, is the machine's; `docker.remote_daemon` otherwise). Verified on OrbStack on an Apple silicon Mac; not verified on Docker on Linux, Docker Desktop, rootless Docker or Podman. A container that cannot make the user namespaces the daemon's sandbox needs refuses to start the daemon, and the host is lost with the daemon's reason.
- **A root key** (`--master-key-ref`). Each host's bearer token is derived from a key the node keeps in the secret plane, and the plane keeps nothing in clear: a node that stores secrets in clear refuses to start with the Docker backend (`--master-key-ref` is the reason it says).
- **The Workspace image, built from the version the node links.** `scripts/workspace-image.sh` builds it from the Workspace module's source at the version in `go.mod` and writes the seccomp profile the image runs under. The image is never pulled from a registry. A node refuses a host whose daemon is another version than the one it links, so an image built for another node is not used by this one.

## Building the image

```
scripts/workspace-image.sh                 # arbor-workspace:<version>
scripts/workspace-image.sh my-tag          # or a tag of your own
WORKSPACE_SRC=~/src/workspace scripts/workspace-image.sh   # from a checkout, which must be the tag, clean
```

It builds the Workspace repository's own `deploy/docker` Dockerfile with two changes, both checked by the script and refused where the Dockerfile no longer has the shape it edits: the daemon is stamped with its version (`-X main.version`), and its configuration says `shell.caller_env: true`, which is what lets a workspace's `coding.env` reach its commands. It needs the network once, for the base images and the packages the image installs (`git`, `bubblewrap`); a second build is cached. It writes the profile to `~/.arbor/workspace-image/<version>/bwrap-seccomp.json` (`PROFILE_OUT` names another place). It starts no container.

## Starting the node

```
arbor serve \
  --master-key-ref secret:env/root \
  --coding-docker-image arbor-workspace:v0.13.0 \
  --coding-docker-seccomp ~/.arbor/workspace-image/v0.13.0/bwrap-seccomp.json
```

and, in the environment's settings, the choice of where its workspaces live:

```
arbor settings replace   # or the console: coding.workspace.provisioner
{"coding": {"workspace": {"provisioner": "docker", "host": {"cpus": 2, "memory_mib": 4096}}, "repo": {...}}}
```

The two halves are separate on purpose. **The flags are the machine's**: what image runs, under what profile, how large a host may be, how long things take. **The settings are the environment's**: which of its workspaces go where. A session, an actor or the bundle cannot set any of the settings below (they are `scope=env`), and no setting or flag lets anything but the operator's own flag name an image. **Who can write the settings is wider than that**: anyone who holds `settings:write` on the environment can write them (the environment's document, the overrides and the draft all take `scope=env` keys), so they can put an environment's workspaces on Docker or off it and choose a host's size within the node's ceilings, as they can already choose `coding.sandbox` and `coding.repo`. The ceilings and the image are the flags' and no setting moves them.

### Settings (the environment's, the `coding` section)

| Key | Default | What |
|---|---|---|
| `coding.workspace.provisioner` | `local` | `local`, or `docker`. A node that was not given the backend refuses the open (`unavailable.workspace_remote`, saying which flag), never opens it local |
| `coding.workspace.host.cpus` | 1 | cores a host may use |
| `coding.workspace.host.memory_mib` | 1024 | memory, no swap beyond it |
| `coding.workspace.host.pids` | 256 | processes (at least 160: each running command holds about ten for its sandbox helper) |

A size past the node's ceilings is refused at the open (`conflict.coding_host_size`), naming the key and the flag.

### Flags (the node's)

| Flag | Default | What |
|---|---|---|
| `--coding-docker-image` | none | the image hosts run (env `ARBOR_CODING_DOCKER_IMAGE`); none: no Docker backend |
| `--coding-docker-seccomp` | none | the profile the image runs under; required with the image |
| `--coding-docker-scope` | `arbor` | the label this node's hosts carry: nodes that share a Docker daemon never list or destroy each other's |
| `--coding-host-max-cpus` / `-max-memory-mib` / `-max-pids` | 4 / 8192 / 1024 | the ceilings over the settings and over the backend's defaults (0: none) |
| `--coding-host-deadline` | 3m | how long a host may take to be ready |
| `--coding-host-reconcile` | 5s | how often the node looks at hosts that need a move |
| `--coding-host-poll` | 2s | how often it reads the processes of a host whose workspace holds a wait or runs one |
| `--coding-host-idle-stop` | 30m | how long a host with nobody using it runs before it is saved and stopped (negative: never) |
| `--coding-host-orphan-every` / `-orphan-grace` | 10m / 15m | how often it looks for hosts no workspace claims, and how long a host must have been there to be destroyed as one |
| `--coding-host-allow-dev-build` | off | open a host whose daemon is a build with no release version (a development node only) |

Constants the node keeps (a host's lease, the backoff of a host that keeps failing, one step's bound) are not flags.

## When Docker does not answer

The node does not need Docker to start. With the backend configured it asks the Docker daemon once at its boot and logs a warning, "no Docker daemon answers", with the error, if it does not; nothing else depends on it until a workspace opens. A workspace opened while Docker is down is "being made" and its calls wait; every pass of the node's sweep that cannot reach Docker is retried and logged, and at the host's deadline (`--coding-host-deadline`, three minutes) the host is lost and the loss says what went wrong last ("the last thing that went wrong was: … the Docker daemon could not be reached"). A lost host with nothing to destroy is recorded at once; one the node could not look for is found by its labels and removed by the orphan sweep when Docker is back. Check, in order: that Docker is running on this machine; that `DOCKER_HOST` (or the default socket) is the one the node was started with, since a node does not use another machine's Docker (`conflict.docker_remote_daemon`); that the image exists (`not_found.workspace_image` names it); and the warning at the boot.

## What a host is, and what is on disk

One container and two named volumes per workspace, on a network of the scope's own, named from the workspace's id with the prefix `arbor-ws-`: `…-tree` (the clone) and `…-data` (the daemon's own state, with its record of the placement). The port of the daemon is published on **127.0.0.1** only, a port Docker chooses.

Everything the node makes carries labels, so it finds its own and no one else's:

| Label | Value |
|---|---|
| `run.loa.arbor.workspace-host` | `true` on the container and its volumes |
| `run.loa.arbor.workspace` | the workspace actor's id |
| `run.loa.arbor.scope` | `--coding-docker-scope` |
| `run.loa.arbor.label.session`, `…generation`, `…environment` | the session, the host's generation, the node's database |

The node keeps a workspace's disk while it is idle (the container is stopped, the volumes stay), while a close could not save everything (the host is stopped and its disk kept until `coding.keep`, seven days by default), and after a host was lost until a new one is made for the workspace. It destroys the container and both volumes when the workspace's session is deleted or purged, when a close saved everything, and when the keep ends; a sweep destroys hosts of this environment whose workspace no longer exists.

**There is no command to list or remove a kept disk yet.** `arbor session workspace list <session> --json` (the route `GET /v1/apps/{app}/m/coding/workspaces?session=<id>`) shows each workspace's `host` (backend, id, state, generation, why it is lost or stopped, last use, last save); the host's `id` is the container's name. By hand:

```
docker ps -a --filter label=run.loa.arbor.workspace-host=true --filter label=run.loa.arbor.scope=arbor
docker volume ls --filter label=run.loa.arbor.workspace-host=true --filter label=run.loa.arbor.scope=arbor
docker network ls --filter label=run.loa.arbor.scope=arbor   # the scope's own network, removed by the sweep with the last host
docker rm -f arbor-ws-<…> && docker volume rm arbor-ws-<…>-tree arbor-ws-<…>-data
```

A disk removed under a workspace is a lost host: the next operation builds a new one from the branch the last save pushed, and says what was not carried over (ignored files, snapshots, running processes and their output).

## What the confinement does, and does not

- **The container** runs the daemon as an unprivileged user (uid 1000) with no added capability, under the Workspace deployment's seccomp profile (Docker's default plus five system calls), with CPU, memory and process limits and no restart policy. The profile and an unmasked `/proc` are what the daemon's own sandbox (bubblewrap) needs to make user namespaces; the daemon proves its confinement at every start and refuses to run a command without it. Commands run under that sandbox, reaching the network only through the daemon's proxy and only the hosts the policy's `coding.network.allow` names.
- **The daemon's listener** is on the container's interface and published to the machine's loopback only. There is no TLS: it is for one machine. **Other containers do not reach it, on an engine that enforces it**: every host of a node's scope joins one network the backend makes (`arbor-ws-net-<scope>`, labelled with the scope, a bridge made with `com.docker.network.bridge.enable_icc=false`), so containers on it do not reach one another and the default bridge does not reach it; the node reaches the daemon through the port published on the machine's loopback. The backend removes the network when the last host of the scope is gone (the orphan sweep). That is the engine's to enforce: Docker Engine on Linux does; **OrbStack's engine does not** (it routes every container to every other whatever the option says, which the test found by running the daemon's own image on a network with the option on and one with it off), so on OrbStack the bearer token alone stops a neighbouring container, and a command inside a workspace has the proxy's reach only. Anything on this machine that can open a loopback port can try the daemon, which answers only to the bearer token; the token is derived per workspace and generation (HMAC under the node's key), is never stored, logged or returned, and the daemon keeps its hash. A host of another generation has another token. **Never rotate or erase the node record `coding-host-key`** (the environment's, in the secret plane's node-owned kind; no secrets command reaches it): every token is derived from it, so a node that reads another key derives other tokens and cannot reach any host made before. The node reads the key at each derivation, so a change is seen at once; a host whose token it no longer derives is lost with a reason that names the key (checked when it looks at the host: within the hour for an open host, at once for one being made), its disk kept, and the next operation builds a new host from the branch the last save pushed, which loses what was not pushed. Back the key up with the plane's other records; there is no way to recover a host from a lost key but to build it again.
- **Commands can read the environment they are given.** A workspace's `coding.env` is resolved on the node at each shell command and sent with that command alone; the command has the values, can print or transform them, and the host redacts a value from what comes back (as `[NAME]`) only where it appears as written. Redaction guards against an accidental echo, not against an agent that transforms a value first. Give a workspace only what its commands should hold. Values are in no argument, row, fact, recorded call, log or error.
- **The repository's credential** is resolved on the node for the call that needs it and sent in that call's metadata; the daemon uses it for git once and keeps nothing.
- **The node never reads the Docker socket's host for anything but its own hosts**, and the image is the operator's: a setting cannot name one.
- **The node's own keys** (`coding-host-key`, the fleet's `fleet-key.*`) are a kind of record in the secret plane that no reference reads: the resolver refuses them in every spelling, for every consumer (an endpoint, a model provider, an outbound target, a connection recipe, a workspace's `coding.env` and repository `auth`), and a settings write that names one is refused. The environment's root key (`--master-key-ref`) is no record, and the resolver refuses a reference that names it in any spelling (`secret:NAME`, `secret:env/NAME`, `${NAME}`, any letter case), for every consumer, before the plane, the process environment or the node's own resolver is asked (`req.invalid`, detail `root_key`); a workspace's `coding.env` and repository `auth` are among them.
- **References to the node's process environment are deny by default.** A repository's `auth` or a `coding.env` value written as `${NAME}` (or a `secret:NAME` that no secret record answers, which falls through to the process environment) reads the node's variable `NAME` only if the operator lists it: `--env-refs NAME` (env `ARBOR_ENV_REFS`; exact names and `PREFIX_*` patterns, comma-separated), or, on a `--dev` node, because a `.env` file defines it. The node's own variables (`ARBOR_*`, the root key's variable, `AWS_*`, `GOOGLE_*`, `GCP_*`, `AZURE_*`) are never readable and a list that names or covers one is a boot error. A reference to an unlisted variable is refused where it is written (the settings write, `req.invalid`, field `coding.env.<NAME>` or `coding.repo.<alias>.auth`, code `env_ref`) and, if it got in some other way, where it is used (a workspace's open, a push or a shell command): "a reference names a process variable the node does not let an app read (the operator lists them with --env-refs)", with the detail "a reference to the process variable NAME is refused: the node reads only the variables its operator lists with --env-refs (env ARBOR_ENV_REFS), or the value goes in the secret plane (arbor admin secret set env/<name>); the node's own variables are never readable". It names the variable and the flag and says nothing of whether the node has it. **Prefer the secret plane**: `arbor admin secret set env/github-token`, then `"auth": "secret:github-token"` and `"APP_TOKEN": "secret:app-token"`; the value is sealed at rest, never in the node's environment and needs no flag.
- **Docker itself is trusted.** Whoever can use the Docker socket owns the machine; the node asks it for containers and volumes of its own scope and nothing else.

## What is not supported

The version a node accepts is the Workspace version it links: from its build information, the replacement's where go.mod replaces the module, and "(unknown)" where it is replaced by a directory (no host opens then, unless `--coding-host-allow-dev-build` and a development daemon). `scripts/workspace-image.sh` stamps the image with the version go.mod requires, which differs from a replaced one: build and link the same.

A workspace on a host cannot fork (its `checkout` is the host's `git_reset`: the branch is moved to the ref, a dirty tree committed first as a checkpoint), has no browser, and cannot open under a policy with `coding.check`, a `coding.sandbox` other than `auto`, or `coding.browser: on` (each refused at the open naming the key: the daemon's own configuration owns what it checks). The paths the owner hides (`coding.paths.deny_read`) and the names Arbor protects are sent in the setup and held by the host's daemon, added to its own; a host whose status counts do not show exactly what was sent is not opened. A push is asked of a person once a session, and the prompt says the branch, the commit and a count of commits, never a path. A host is not saved on a cadence, only at a close, before an idle stop and, on a backend that ends hosts at a lifetime of its own, before that (Docker ends none, and keeps its disk across a stop), and only where the repository's `push` is `branch` and its credential resolves. Docker on another machine, other backends and the cost of a host's time are not built.
