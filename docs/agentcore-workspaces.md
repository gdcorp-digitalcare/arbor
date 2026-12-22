# Workspaces on Amazon Bedrock AgentCore: running the backend

A workspace can live on a **host**: a machine that runs the Workspace daemon, one workspace to a host (`docs/docker-workspaces.md` is the same idea on Docker). This page is for the person who runs a node and wants those hosts to be sessions of an Amazon Bedrock AgentCore Runtime in their own AWS account. What an agent sees, and what differs from a local workspace, is in `docs/model.md` ("Workspaces on a host"); the design is `docs/2026-12-15-design-remote-workspaces.md`.

Nothing here is on by default. A node given none of the `--coding-agentcore-*` flags has no AgentCore backend, builds nothing of this, and reaches no AWS service.

**What has been proved, and what has not.** The backend's code is tested against a model of the service and against the Workspace daemon's stand-in, with no AWS call. The service's own behaviour was measured once, on 2026-12-18, in one account in us-east-1, with the Workspace daemon's AgentCore image: the facts below that say "measured" come from that run. One thing is **not yet done**: a first run against a real runtime by the operator, for which "Setting it up, in order" is the checklist.

## What it is

A host is a **session** of a runtime. AgentCore starts a session at the first request that names its id and ends it by itself (when idle, at its maximum lifetime, or when told to). The node starts a session by running a trivial command in it through the service's command API, which answers with the address of the session's endpoint; it then reaches the daemon there, over https, with every request signed (AWS Signature Version 4, service `bedrock-agentcore`) and the daemon's own token in the header `X-Workspace-Token`. The signature is the service's front door; the token is the daemon's. A host is destroyed by stopping its session.

## What it keeps and does not keep

- **No disk.** Anything a session wrote is gone when it ends. The node therefore **saves the workspace before it ends a host** (to a ref of its own on the repository's remote, `arbor/save/<session>/<name>`, never to the workspace's branch: see "Where saves go") and builds a new host from that ref when the workspace is used again; the agent is told, once, what was restored and what was not. A workspace whose push is `none` is refused at the open, since nothing could be saved.
- **Sessions cannot be listed or described, so the node never asks.** The service has no call that lists or describes sessions, and any request to a session renews a live one and wakes an ended one (which is billed). The node therefore says only what it knows. A host it made is *running* while it is younger than the runtime's idle time (it cannot have ended by idling), *unknown* after that, and *gone* once the runtime's maximum lifetime has passed; a host it has not seen since it started (the node was restarted) is *unknown*. Unknown is not lost: the node does nothing on it, and the answer of the host's own daemon to the next request decides. A restarted node sends no request to any session, so it wakes nothing the service ended while it was down. The orphan sweep for this backend can only work from the workspaces' own rows: a session that no row names ends by the runtime's idle timeout and maximum lifetime.
- **A session the service ended is made again by the next request**, at the same address, on a fresh machine, with the daemon unplaced (measured: the same URL, about 1.3 s). The node treats that as a lost host: the operation that found it does not answer the agent with the daemon's refusal; the dead host's session is ended, the workspace is built again from its last save, and the operation waits for the new host.
- **Session storage** (a Preview feature of AgentCore that survives a stop) is not used: it held 1 GB and about 160,000 files in the measurement, too little for a build, and the host's own disk (32 GB with the large configuration) is where builds go.

## What the runtime must be

Made by the operator, once per size, from the Workspace project's AgentCore image (`deploy/agentcore`, built with its `build.sh`; the image reads no secret and holds no cloud client). The settings the node depends on:

| Setting | Value |
|---|---|
| protocol | MCP |
| network | PUBLIC |
| platform version | V2 (the default for a new runtime) |
| allowed ports | one entry, 8000, so that the control routes and `/ping` are reachable through the session endpoint (measured: they are) |
| request header allowlist | `X-Workspace-Token` |
| environment | `WORKSPACE_TOKEN_HASH`: the hash of the runtime's bootstrap secret (see "The bootstrap secret") |
| lifecycle | an idle timeout the node's idle stop fires before, and a maximum lifetime; both are told to the node (`--coding-agentcore-idle-timeout`, `--coding-agentcore-max-lifetime`) |
| resource configuration | for a larger size, `minimumMemoryInMiB` (8192 gave 8 vCPU, 32 GB of memory and 32 GB of disk in the measurement; the default is 2 vCPU, 8 GB and 9.8 GB) |

**A size is a runtime.** The service fixes a session's resources by its runtime, so the node is given one runtime per size, and a host is made in the smallest that has what the workspace asks (`coding.workspace.host.cpus` and `memory_mib`, within the node's ceilings, `--coding-host-max-cpus` and `--coding-host-max-memory-mib`: raise them to the largest runtime's figures or a larger host is refused). Changing a runtime's configuration takes about four minutes (the service builds a snapshot) and does not touch sessions already running.

## Starting the node

```
arbor serve \
  --master-key-ref secret:env/root \
  --coding-agentcore-region us-east-1 \
  --coding-agentcore-runtime "name=small,arn=arn:aws:bedrock-agentcore:us-east-1:<account>:runtime/<id>,cpus=2,memory_mib=8192" \
  --coding-agentcore-runtime "name=large,arn=arn:aws:bedrock-agentcore:us-east-1:<account>:runtime/<id>,cpus=8,memory_mib=32768" \
  --coding-agentcore-idle-timeout 90m --coding-agentcore-max-lifetime 8h \
  --coding-host-idle-stop 30m \
  --coding-host-max-cpus 8 --coding-host-max-memory-mib 32768
```

and in the environment's settings, `{"coding": {"workspace": {"provisioner": "agentcore", "host": {"cpus": 4, "memory_mib": 16384}}}}`. The flags are the machine's; the setting is the environment's, as for Docker.

**The idle arithmetic.** The node saves and ends an idle host itself, and that must happen before AgentCore ends the session on its own, or what was not saved is lost. Its idle stop (`--coding-host-idle-stop`, default 30 minutes) plus what a save takes (up to 2 minutes, the quiet of the host's processes up to 1 minute, a sweep and a lease: about 3 minutes 35 seconds in all) must be less than the runtime's idle timeout. With AgentCore's own default idle timeout of 15 minutes, **the node refuses to boot unless its idle stop is below about 11 minutes** (11m25s). Either lower the node's idle stop, or raise the runtime's idle timeout: it is `lifecycleConfiguration.idleRuntimeSessionTimeout` of the runtime, 60 to 28,800 seconds, set when the runtime is created or updated (`aws bedrock-agentcore-control update-agent-runtime`, or the SDK; a recent AWS CLI or SDK is needed for the runtime settings above), and told to the node with `--coding-agentcore-idle-timeout`. The example above gives the runtime 90 minutes and keeps the node's 30.

The node refuses to start, saying which flag, when the configuration is incomplete (a runtime with no region, a runtime named without its ARN or its sizes, an ARN in another region than `--coding-agentcore-region`, two runtimes of one name), and when its idle stop cannot fire before the service's idle timeout (the arithmetic above). The node's AWS credentials are the SDK's default chain (environment, a shared profile, SSO, a container or instance role): they are never a setting, never stored in a row and never logged. Credentials that cannot be loaded stop the request before it is sent, with a message that says so; a brief failure of the service they come from (a network error, throttling, a service that failed) is retried like any other call that could not be carried, and no credentials configured, an expired SSO session or access denied are final and are the operator's to put right (`aws sso login`, or a role).

**The address of a session is checked before it is kept.** The service says where a session's endpoint is in a response header, and the node signs requests to it and sends the daemon's token and the repository's credential there, so a value that is not an AgentCore session address of the configured region is refused. It must be https, with no user, path or port other than 443, and its host must be exactly `<id>.runtime.bedrock-agentcore.<region>.on.aws`: one id label, the labels `runtime` and `bedrock-agentcore`, the configured region, and `on.aws` (for the `aws` partition; a node of any other partition is refused at the boot until that partition's session domains are known, since none has been seen). This is the form the first live run read on 2026-12-18 in us-east-1 (an id of 24 characters), and the form that answered the control routes and the MCP route over SigV4; it is not the API's address (`bedrock-agentcore.<region>.amazonaws.com`). Any other host, another service's, a name a customer chose to look like this one, an address with no region, is logged with its host, never stored or used, and not retried; a response with no address is retried until the host's deadline, and if it never comes the runtime probably lacks the allowed port.

## The node's role, and who must not hold it

The node needs three actions on the runtimes it is given, and nothing else of AgentCore's. (The command action is there only because the command API is what returns a session's address; the SDK models a plain invocation as returning the address too, which would have let the role do without the command action. Measured on 2026-12-18 with a raw signed request: a plain invocation answers 200 and returns no session-endpoint header (only the session and request ids), so the command API stays the way a session is started and its action stays in the role.)

```json
{
  "Version": "2012-10-17",
  "Statement": [{
    "Effect": "Allow",
    "Action": [
      "bedrock-agentcore:InvokeAgentRuntimeCommand",
      "bedrock-agentcore:InvokeAgentRuntimeProxy",
      "bedrock-agentcore:StopRuntimeSession"
    ],
    "Resource": [
      "arn:aws:bedrock-agentcore:us-east-1:<account>:runtime/<id>",
      "arn:aws:bedrock-agentcore:us-east-1:<account>:runtime/<id>/runtime-endpoint/DEFAULT"
    ]
  }]
}
```

List one pair of resources for each runtime. The node does not need the control-plane actions (it never creates or changes a runtime) and does not need `InvokeAgentRuntime`. The exact resource forms each action takes were not all verified against AWS's reference: check the first denial, if any, and widen only to the runtime's own ARNs.

**`InvokeAgentRuntimeCommand` is the dangerous one.** It runs a command as root in a session's container (measured: user 0), outside the daemon's sandbox and outside the daemon's token: whoever holds it can read the workspace, the credentials a clone and a push carry while they are used, and the environment of the container, in every session of the runtimes the permission names. The node uses it for one thing, a command that does nothing, to begin a session. So:

- `bedrock-agentcore:InvokeAgentRuntimeProxy` is the same kind of permission: it reaches any path of the daemon (its control routes, its tools) through a session's address, so it is held by the node's role alone too, never by a person's everyday role or an agent's;
- grant the command permission **only to the node's own role**, on the runtimes' ARNs and no wider;
- do not give it to a person's everyday role, to an agent's role, to a CI role or to a role of an application above the node. An engineer who must debug a session assumes a separate, logged role for that day;
- turn on CloudTrail data events for the command and proxy actions on these runtimes, and alert on any caller but the node's role;
- the daemon's token does not defend against it, and the signature does not either: the permission is the boundary.

The microVM is the outer boundary between one session and another; the daemon's own sandbox and egress proxy keep a command an agent runs away from the push credential and from the execution role's credentials at the metadata address (measured: a confined command is refused it; an unconfined root process is not). The runtime's execution role needs only to pull its image and write its logs (measured: that was enough to start the image).

## The bootstrap secret

A runtime has one environment, so every session of it starts a daemon holding the same token hash, while the node gives each host a token of its own. The two meet in a **bootstrap secret** per runtime:

- the node derives it, and keeps it nowhere: an HMAC of a fixed label, the runtime's ARN and the runtime's **epoch**, under the same node record the hosts' tokens come from (`coding-host-key`). The secret is in no row, no log line and no error's reason, and nobody is shown it. Its **hash** is printed by the admin command below and lives in the runtime's environment as `WORKSPACE_TOKEN_HASH`, where anyone who can read the runtime's configuration can read it (a hash does not open a daemon). With it the Workspace daemon starts unplaced and takes that secret alone (its `first_call` mode);
- the first request to a new host's daemon, the `PUT /control/setup`, carries the secret and the SHA-256 of the **host's own** token (`token_sha256`). From the daemon's answer on it takes that token alone and refuses the secret, and the node uses the host's token for every request after. The secret is never sent to a daemon known to be pinned;
- the epoch is part of each runtime's flag, `--coding-agentcore-runtime "name=...,arn=...,cpus=...,memory_mib=...,epoch=N"` (from 1; 1 when left out). Rotating the secret is raising the epoch without touching the host key, and the host key is not rotated by it.

The hash is printed by an operator's command, which reads the key through the node and never from a file, and prints the hash and nothing of the secret:

```
arbor admin host bootstrap get --runtime large
arbor admin host bootstrap get --runtime large --json | jq -r .sha256
```

It needs the `admin:read` scope and is not in the permission recipe a coding agent runs under. **Rotation:** raise `epoch` for the runtime on every node, restart them, read the new hash, update the runtime's environment with it (a runtime update takes about four minutes, and does not touch sessions running). Sessions started before keep their pin and are unaffected. A host woken from a no-disk stop after the rotation but before the runtime was updated is met with a secret its fresh daemon does not take: it is lost with the reason naming the epoch as the likely cause, and the workspace is rebuilt once the runtime has the new hash.

**A session that is woken.** When a request to an open host is refused (401) with the host's token, the node does not assume the session is foreign. On a backend that keeps no disk it asks the daemon's status with the bootstrap secret, twice: a daemon that holds no workspace is a machine the service made again, the host is ended as an emptied one, and the workspace is rebuilt from its last save; a daemon that refuses the secret too is read once more with the host's own token (another node may have pinned it between the reads, which is no mismatch); if that is refused as well it is a runtime the node holds another epoch for, or not this node's, and the host is lost with a reason that says so, never retried in a loop; a daemon that takes the secret and holds a workspace belongs to another session (the id was reused, or taken), which is logged as a warning and the host is lost. The secret is in none of the three; the hash is where the paragraph above says, and nowhere else the node writes.

## Your laptop: from nothing to an agent working in a remote workspace

The steps below take a laptop with Docker, the AWS CLI and a signed-in AWS profile to an Arbor node whose agent opens a workspace in an AgentCore session, edits, builds and pushes. Each was run, in this order, from an empty data directory, on 2026-12-19 (the costs and the places where the steps differ from what one would guess are noted where they matter). Every command is for zsh or bash; variables are written `${NAME}` because zsh reads `$NAME:x` as a modifier.

You need: the `arbor` binary of this repository's head; Docker that can build `linux/arm64`; `git`; `python3`; the AWS CLI v2 with a profile whose permission set may create an AgentCore runtime and an IAM role named `loa-workspace-agentcore*` (the example uses the account's `loa-workspace` profile); a GitHub fine-grained token for one repository (Contents read and write, Metadata read) in a file only you read, such as `~/.secrets/workspace_scratch_pat.txt`; and a model the node can reach. **Models tried:** a local `qwen3.8:27b` through Ollama (`ollama pull qwen3.8:27b`, the node's default) did the whole of step 9, from opening the workspace to the commit, in about 75 seconds; `gemma4:12b` did not complete it (it called the workspace's tools again and again while its host was being made). Use a model of 27B or more.

### 1. Sign in, and keep the profile signed in

Make the profile with `aws configure sso` (it writes the `sso_session` form: a `[sso-session ...]` block and `sso_session = ...` in the profile), then:

```
aws sso login --profile loa-workspace
export AWS_PROFILE=loa-workspace AWS_REGION=us-east-1
aws sts get-caller-identity
```

No key is exported, ever: the node reads the profile itself, and the SDK renews the role's credentials (and, with the `sso_session` form, the SSO access token too, from its refresh token) for the length of the SSO session. Two warnings, both met in the proof run.
- **The legacy profile form** (`sso_start_url`, `sso_region`, `sso_account_id` and `sso_role_name` in the profile, with no `sso_session`) has no refresh token: its access token lasted about 40 minutes, after which the SDK, the node and boto3 see an expired session. The mixed form (those lines kept beside `sso_session`) works, the SDK taking the session; the legacy lines can be dropped.
- **`aws sts get-caller-identity` can answer from the CLI's own cache after the access token the SDK needs has expired.** The node then says, as a lost host's reason, "the node's AWS credentials could not be loaded, or have expired (an SSO session that ended needs aws sso login)": run `aws sso login` again; a workspace opened after it works without restarting the node.

### 2. The image

```
git clone https://github.com/loaapp/workspace && cd workspace
git checkout v0.13.2            # the version your node links: github.com/loaapp/workspace in go.mod
deploy/agentcore/build.sh       # linux/arm64, with Rust; --toolchain none for a smaller one
ACCOUNT=$(aws sts get-caller-identity --query Account --output text)
REGISTRY=${ACCOUNT}.dkr.ecr.${AWS_REGION}.amazonaws.com
aws ecr describe-repositories --repository-names loa-workspace-agentcore >/dev/null 2>&1 \
  || aws ecr create-repository --repository-name loa-workspace-agentcore
aws ecr get-login-password | docker login --username AWS --password-stdin ${REGISTRY}
docker tag workspace-agentcore:v0.13.2-rust1.100.1-arm64 ${REGISTRY}/loa-workspace-agentcore:v0.13.2-rust
docker push ${REGISTRY}/loa-workspace-agentcore:v0.13.2-rust
```

The image must be built from exactly the Workspace version the node links. Until the node links a version whose image is stamped with its version (v0.13.3 stamps; v0.13.2, which this repository's `go.mod` pins today, does not), the node says "this host's daemon is a development build" and refuses it: start the node with `--coding-host-allow-dev-build` (step 5), and drop the flag when `go.mod` moves to a stamped version.

### 3. The role the runtime runs as

```
ROLE=loa-workspace-agentcore-laptop-exec
aws iam create-role --role-name ${ROLE} --assume-role-policy-document "$(cat <<EOF
{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"bedrock-agentcore.amazonaws.com"},"Action":"sts:AssumeRole",
 "Condition":{"StringEquals":{"aws:SourceAccount":"${ACCOUNT}"},"ArnLike":{"aws:SourceArn":"arn:aws:bedrock-agentcore:${AWS_REGION}:${ACCOUNT}:*"}}}]}
EOF
)"
aws iam put-role-policy --role-name ${ROLE} --policy-name runtime --policy-document "$(cat <<EOF
{"Version":"2012-10-17","Statement":[
 {"Effect":"Allow","Action":["ecr:BatchGetImage","ecr:GetDownloadUrlForLayer"],"Resource":"arn:aws:ecr:${AWS_REGION}:${ACCOUNT}:repository/loa-workspace-agentcore"},
 {"Effect":"Allow","Action":"ecr:GetAuthorizationToken","Resource":"*"},
 {"Effect":"Allow","Action":["logs:CreateLogGroup","logs:DescribeLogStreams","logs:CreateLogStream","logs:PutLogEvents"],
  "Resource":["arn:aws:logs:${AWS_REGION}:${ACCOUNT}:log-group:/aws/bedrock-agentcore/runtimes/*","arn:aws:logs:${AWS_REGION}:${ACCOUNT}:log-group:/aws/bedrock-agentcore/runtimes/*:log-stream:*"]},
 {"Effect":"Allow","Action":"logs:DescribeLogGroups","Resource":"arn:aws:logs:${AWS_REGION}:${ACCOUNT}:log-group:*"}]}
EOF
)"
```

This is the runtime's own role (pull the image, write its logs), not the node's: the node's is your profile's, whose permissions are in "The node's role" above.

### 4. The runtime, first pass

The AWS CLI cannot say a runtime's allowed ports, which the session address needs, so `scripts/agentcore-runtime.py` makes the runtime. (It is Python only for that reason: an `arbor admin` command in Go, over the AWS SDK the node already links, is to replace it: a row of `docs/roadmap.md`.) It takes the profile's credentials from the CLI in memory (nothing exported or written) and waits until the runtime is ready (about four minutes after a change):

```
python3 -m venv ~/.agentcore-venv && ~/.agentcore-venv/bin/pip install boto3
~/.agentcore-venv/bin/python scripts/agentcore-runtime.py create --name loa_workspace_agentcore_laptop \
  --image ${REGISTRY}/loa-workspace-agentcore:v0.13.2-rust --role-arn arn:aws:iam::${ACCOUNT}:role/${ROLE}
```

It prints `RUNTIME_ID` and `RUNTIME_ARN`; keep both. (A runtime created a moment after its role may be refused while the service learns of the role: the script asks again for up to three minutes.) The runtime holds a placeholder hash until step 6.

### 5. The node

The node seals its secrets under a root key that you keep and the database does not hold; without it the database cannot be read again. Keep it in the keychain:

```
security add-generic-password -a "${USER}" -s arbor-laptop-rootkey -w "$(openssl rand -base64 32)" -U
export ARBOR_ROOTKEY=$(security find-generic-password -a "${USER}" -s arbor-laptop-rootkey -w)
arbor serve --listen 127.0.0.1:8791 --data-dir ~/.arbor/laptop --store sqlite --ephemeral memory \
  --master-key-ref '${ARBOR_ROOTKEY}' \
  --coding-agentcore-region ${AWS_REGION} \
  --coding-agentcore-runtime "name=small,arn=<RUNTIME_ARN>,cpus=2,memory_mib=8192,epoch=1" \
  --coding-agentcore-idle-timeout 15m --coding-agentcore-max-lifetime 1h --coding-host-idle-stop 5m \
  --coding-host-max-cpus 2 --coding-host-max-memory-mib 8192 --coding-host-allow-dev-build \
  --model qwen3.8:27b
```

`arbor dev watch` takes the same `--coding-*` flags. The idle stop (5 minutes) plus a save must be shorter than the runtime's idle timeout (15 minutes); the node refuses to boot otherwise. The model flags are the node's default model (`--model`, `--model-api`, `--model-base-url`); any model it can reach will do.

The node makes its own **coding-host key** the first time a host is made, and keeps it in its database, sealed by the root key. Do not delete either: the hosts' tokens and the runtime's bootstrap secret are derived from it, so a database made anew, or restored without it, has a different key and needs steps 6 and 4's hash again.

Your commands to the node need its local token (a file in the data directory, for a node on 127.0.0.1): add `--server http://127.0.0.1:8791 --token "$(<~/.arbor/laptop/arbor.token)"` to each, or set them once as shell variables as the examples below do.

### 6. The hash into the runtime

```
A=(--server http://127.0.0.1:8791 --token "$(<~/.arbor/laptop/arbor.token)")
HASH=$(arbor admin host bootstrap get --runtime small --json "${A[@]}" | python3 -c 'import sys,json;print(json.load(sys.stdin)["sha256"])')
~/.agentcore-venv/bin/python scripts/agentcore-runtime.py set-hash --id <RUNTIME_ID> --hash ${HASH}
```

A second wait of about four minutes. From now on a new session's daemon takes only the node's bootstrap secret (see "The bootstrap secret" above).

### 7. The push token, by reference

```
arbor admin secret set app/laptop/gh_scratch --from-file ~/.secrets/workspace_scratch_pat.txt "${A[@]}"
```

The CLI reads the file, drops one trailing newline and prints the record without its value. The app names it only as `secret:gh_scratch`; the token is never in a setting, a log or a message.

### 8. The app and the environment's settings

```
arbor init --name laptop --dir laptop && cd laptop
cat > app.ts <<'EOF'
import { agent, bundle, workspace } from '@arbor/sdk';

const coder = agent('coder', {
  instructions:
    'You work in the repository app. Open a workspace on it first (spawn, template workspace, task app, name repo). ' +
    'Do what you are asked with the ws_ tools, commit, push with ws_push, and say what you did.',
})
  .wake('chat')
  .subagents(workspace);

export default bundle({ app: 'laptop', roots: [coder], session: { exposed: [coder] }, uses: { coding: {} } });
EOF
arbor deploy "${A[@]}"        # releases the app; it says the revision waits for the repository: that is the next command
arbor settings set coding.repo.app.url=https://github.com/<owner>/<repository>.git coding.repo.app.push=branch \
  coding.repo.app.auth=secret:gh_scratch coding.workspace.provisioner=agentcore \
  coding.workspace.host.cpus=2 coding.workspace.host.memory_mib=8192 "${A[@]}"
arbor draft publish "${A[@]}"
```

`push=branch` is required: a host's disk is not kept, so a workspace whose work is never saved would lose it when the session ends (the save is made under this setting, but it goes to the save ref, not the branch) (the node refuses to open one with push `none`). The `coding.trifecta` warning the deploy prints (a workspace that reads untrusted text, holds a credential and can push) is a fact to read once, not an error: set `coding.trifecta: acknowledged` when you have.

### 9. Use it

```
SID=$(arbor session open --app laptop "${A[@]}")
arbor session chat --session ${SID} --app laptop "${A[@]}"
```

Ask for something small: "open a workspace, add a file hello.txt saying hi, commit it and push". **The first `ws_push` of a session waits for a person**: the agent says it is waiting, and `arbor session call list --session ${SID} --app laptop "${A[@]}"` shows the call; approve it with `arbor session call answer --session ${SID} --app laptop --call <id> --approve "${A[@]}"` (the chat command shows it too). The first operation waits for the host (about 15 to 30 seconds: the session starts in 5 to 11 seconds, the daemon is told its setup, the repository is cloned). `arbor session workspace list ${SID} --app laptop` shows the workspace and its branch (`arbor/<session>/repo`); the branch is in your repository after the approved push, and not before. Idle for five minutes and the node saves and ends the host; the next operation builds a new one from the save, and the agent is told which ref it began from and when it was saved (the proof stopped the session from outside and asked the agent what was in the file: a new host, built from the pushed commit, answered in under a minute, with the file as it was pushed).

### 10. Close and tear down

```
arbor session terminate --session ${SID} --app laptop --yes "${A[@]}"       # saves, ends the host
# stop the node (Ctrl-C), then:
~/.agentcore-venv/bin/python scripts/agentcore-runtime.py delete --id <RUNTIME_ID>
aws iam delete-role-policy --role-name ${ROLE} --policy-name runtime && aws iam delete-role --role-name ${ROLE}
aws logs delete-log-group --log-group-name /aws/bedrock-agentcore/runtimes/<RUNTIME_ID>-DEFAULT
```

An idle runtime costs nothing; a session is billed for the CPU and memory it holds while it runs (see AWS's price list; the whole proof run of this section, three short sessions and two runtime builds, cost under a dollar). The pushed branch and the save ref stay in the repository; delete both there when you are done (`git push origin --delete arbor/save/<session>/<name>` for the save, and the branch if it was pushed). Keep the image (cents a month) or remove its tag with `aws ecr batch-delete-image`.

## Where saves go

A host here keeps no disk, so the node saves the workspace before it ends the host: at a close, before an idle stop and before the runtime's lifetime ends it. A save is the node acting at a moment it chose, with a credential it holds; nobody reviewed what it carries. So a save never writes the workspace's branch, which is the ref a person consumes.

- **The save ref.** The node's setup names `save_branch`, `arbor/save/<session>/<name>` (the session's short id and the workspace's name, the same rule as the branch's, `coding.SaveBranchOf`), and a save pushes the tree's head to that ref and to nothing else. A host that keeps its disk (Docker) sends none and its save is as it always was.
- **Saves are not reviewed work.** The save ref holds whatever the tree held, checkpointed, with the paths the owner protects or hides left out. Treat it as a place to rebuild from, not to deliver from.
- **Only an approved push writes the branch.** `ws_push` still asks a person once a session; when it succeeds it writes the branch and also moves the save ref to the pushed commit (a fast-forward, never forced), so a rebuild never begins from a tree older than a push.
- **A rebuild restores from the save ref.** A host built again begins its tree from the save ref where the remote has it, else from the branch, else from the repository's ref, and the agent is told once which: for a save, "its tree is the save <ref> as it was saved at <commit> (<time>); a save is not reviewed work and is not the branch".
- **A name that is already taken.** A new workspace whose save ref (or branch) already exists on the remote is refused rather than opened over it; open it under another name.
- **When you are done**, delete the save ref in the repository along with any branch you do not need. The node does not delete either.

## What is not built yet

- **A live check.** The provisioner and the signer have never talked to AWS. The first run is the operator's: open one workspace, use it, let it go idle, use it again, and read the logs.
- **What an operator sees during a long build** (measured 2026-12-18, a cargo build of ripgrep on 2 vCPU: 1m50): a command that outlasts 90 seconds becomes a background process and its call answers at once, saying so ("still running after 90s: it is now background process p1"); operations posted meanwhile queue behind the call while it runs and then run, and after it became a process they run at once, so the workspace is never refused as busy. The process is read with `process` (wait, output, list; `arbor session workspace processes`).
- **A wake or a restart is answered, not failed.** When the service ended a session and a request made another, the first operation is answered with the host-starting refusal (a retryable "the host is being built again"), never the daemon's 401; the actor is told by the `coding.host` notice what the new host is: the saved branch and when it was saved, or that nothing had been saved and the tree is a fresh clone of the base ref. A host built again is set up with the policy current at the rebuild (what it may reach, push or run), not the one the workspace opened with.
- **The first operation after a restart or a wake is slow**: a new, empty machine begins in about two to five seconds, the workspace is then cloned and built again; for a large Rust project that is the build's cold time (measured: 3.6 minutes for nushell on 8 vCPU).
