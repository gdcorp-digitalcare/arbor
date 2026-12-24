#!/usr/bin/env python3
"""Makes, updates and deletes the AgentCore runtime a node's workspaces run in (docs/agentcore-workspaces.md).

The AWS CLI cannot say a runtime's allowed ports, which the session endpoint needs, so this script does what the CLI cannot.
It needs boto3 (python3 -m venv ~/.agentcore-venv && ~/.agentcore-venv/bin/pip install boto3) and a signed-in profile
(aws sso login --profile <name>, then AWS_PROFILE=<name>). It takes the profile's credentials from the AWS CLI's own
resolver, in memory: nothing is exported, written to a file or printed.

  agentcore-runtime.py create --name loa_ws_small --image <ecr uri> --role-arn <arn> [--idle 900] [--max-life 3600] [--memory-mib 8192]
  agentcore-runtime.py set-hash --id <runtime id> --hash <sha256 from `arbor admin host bootstrap get`>
  agentcore-runtime.py delete --id <runtime id>

It waits until the runtime is ready (about four minutes after a change) and prints the id and the ARN, which the node's
--coding-agentcore-runtime flag takes.
"""
import argparse, json, os, subprocess, sys, time

import boto3

REGION = os.environ.get("AWS_REGION", "us-east-1")
PLACEHOLDER = "0" * 64  # the hash of nothing a node can make: the runtime takes no caller until set-hash


def session():
    profile = os.environ.get("AWS_PROFILE")
    if not profile:
        sys.exit("AWS_PROFILE is not set: export AWS_PROFILE=<your SSO profile> (no keys), after aws sso login --profile <it>")
    out = subprocess.run(["aws", "configure", "export-credentials", "--profile", profile, "--format", "process"], capture_output=True, text=True)
    if out.returncode != 0:
        sys.exit("the AWS CLI has no credentials for profile %s: run aws sso login --profile %s" % (profile, profile))
    c = json.loads(out.stdout)
    return boto3.Session(aws_access_key_id=c["AccessKeyId"], aws_secret_access_key=c["SecretAccessKey"], aws_session_token=c.get("SessionToken"), region_name=REGION)


def control():
    return session().client("bedrock-agentcore-control")


def wait_ready(ctl, rid):
    start, last, made = time.time(), None, time.time()
    while time.time() - start < 1500:
        if time.time() - made > 300:
            ctl, made = control(), time.time()  # the credentials are renewed inside a long wait
        r = ctl.get_agent_runtime(agentRuntimeId=rid)
        if r["status"] != last:
            print("  status %s after %ds" % (r["status"], time.time() - start), flush=True)
            last = r["status"]
        if r["status"] == "READY":
            return r
        if r["status"].endswith("FAILED"):
            sys.exit("the runtime failed: %s" % r.get("failureReason", ""))
        time.sleep(10)
    sys.exit("the runtime was not ready in 25 minutes")


def create(a):
    ctl = control()
    kw = dict(
        agentRuntimeName=a.name,
        agentRuntimeArtifact={"containerConfiguration": {"containerUri": a.image}},
        roleArn=a.role_arn,
        networkConfiguration={"networkMode": "PUBLIC"},
        protocolConfiguration={"serverProtocol": "MCP"},
        requestHeaderConfiguration={"requestHeaderAllowlist": ["X-Workspace-Token"]},
        lifecycleConfiguration={"idleRuntimeSessionTimeout": a.idle, "maxLifetime": a.max_life},
        environmentVariables={"WORKSPACE_TOKEN_HASH": a.hash or PLACEHOLDER, "WORKSPACE_SETUP": "first_call"},
        allowedPorts=[{"port": 8000}],
    )
    if a.memory_mib:
        kw["resourceConfigurations"] = [{"minimumMemoryInMiB": a.memory_mib}]
    # a role made a moment ago is not yet known everywhere: the service says it cannot pull the image, and is asked again
    for attempt in range(18):
        try:
            r = ctl.create_agent_runtime(**kw)
            break
        except ctl.exceptions.ValidationException as e:
            if "Access denied while validating ECR" not in str(e) or attempt == 17:
                raise
            print("  the role is not known to the service yet; trying again in 10 s", flush=True)
            time.sleep(10)
    print("created", r["agentRuntimeArn"])
    wait_ready(ctl, r["agentRuntimeId"])
    print("RUNTIME_ID=%s\nRUNTIME_ARN=%s" % (r["agentRuntimeId"], r["agentRuntimeArn"]))


def set_hash(a):
    ctl = control()
    cur = ctl.get_agent_runtime(agentRuntimeId=a.id)
    # UpdateAgentRuntime takes the whole configuration: the current one, with the change
    members = ctl.meta.service_model.operation_model("UpdateAgentRuntime").input_shape.members
    kw = {k: cur[k] for k in members if k in cur and k not in ("agentRuntimeId", "clientToken")}
    kw["agentRuntimeId"] = a.id
    env = dict(cur.get("environmentVariables", {}))
    env["WORKSPACE_TOKEN_HASH"] = a.hash
    kw["environmentVariables"] = env
    ctl.update_agent_runtime(**kw)
    wait_ready(ctl, a.id)
    print("the runtime holds the hash")


def delete(a):
    ctl = control()
    ctl.delete_agent_runtime(agentRuntimeId=a.id)
    for _ in range(60):
        try:
            ctl.get_agent_runtime(agentRuntimeId=a.id)
        except ctl.exceptions.ResourceNotFoundException:
            print("deleted")
            return
        time.sleep(10)
    sys.exit("the runtime is still being deleted")


def main():
    p = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    sub = p.add_subparsers(dest="cmd", required=True)
    c = sub.add_parser("create")
    c.add_argument("--name", required=True)
    c.add_argument("--image", required=True)
    c.add_argument("--role-arn", required=True)
    c.add_argument("--idle", type=int, default=900)
    c.add_argument("--max-life", type=int, default=3600)
    c.add_argument("--memory-mib", type=int, default=0)
    c.add_argument("--hash", default="")
    c.set_defaults(fn=create)
    h = sub.add_parser("set-hash")
    h.add_argument("--id", required=True)
    h.add_argument("--hash", required=True)
    h.set_defaults(fn=set_hash)
    d = sub.add_parser("delete")
    d.add_argument("--id", required=True)
    d.set_defaults(fn=delete)
    a = p.parse_args()
    a.fn(a)


if __name__ == "__main__":
    main()
