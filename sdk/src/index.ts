// @arbor/sdk: author Arbor bundles in TypeScript (docs/model.md §6,
// docs/scripting.md).

export { actor, isActorDef, isMessage, isStepsCap, type ActorConfig, type ActorCtx, type ActorDef, type ActorInfo, type ActorMessage, type ActorSpawnOptions, type Address, type CallOptions, type RecordedCall, type ChildHandle, type EmitOptions, type LedgerEntry, type LedgerReader, type Receive, type Sender, type SendOptions, type SubscribeSource, type Via, type MessageHandle, type Withdrawal } from './actor';
export { type ActorActivation } from './actorRuntime';
export { agent, loopReceive, extend, fromVar, agentName, isReservedToolName, modelRolePattern, reservedToolNames, defaultReplyRetries, maxReplyRetries, type AgentConfig, type AgentDef, type InstanceMode, type Instructions, type ManifestModelDefaults, type ModelDefaults, type ModelOptions, type ReplyDecl, type ServerTools, type ReplyOptions, type VarRef } from './agent';
export { webSearch, webFetch, type ServerTool, type UserLocation, type WebFetchOptions, type WebSearchOptions } from './servertools';
export { skill, skillNamePattern, type AgentSkillRef, type ManifestAgentSkill, type ManifestSkill, type SkillConfig, type SkillDef, type SkillEntry, type SkillsOptions } from './skills';
export { prompt, fromPrompt, fromPromptFile, promptIdPattern, promptRefPattern, promptSources, type PromptDecl, type PromptRef, type PromptSource } from './prompts';
export { implicitParticipantRole, type ParticipantInfo, type ParticipantJoin, type ParticipantRole, type ParticipantsDecl, type Speaker } from './participants';
export { bundle, type Bundle, type BundleDef, type BundleUses, type ConnectionName, type CodingDecl, type ConsoleDecl, type Definition, type ExposedDecl, type ExposedEvents, type Manifest, type ManifestAgent, type ManifestPeerEdge, type ManifestSchedule, type ManifestSession, type ModelRoleDecl, type PartitionDecl, type PartitionMode, type PeerDecl, type EndpointConnection, type HttpEndpointDecl, type HttpMethod, type ScheduleDecl, type SessionDecl } from './bundle';
export { connectionNamePattern, isConnectionNeeded, type ConnectionDecl, type ConnectionHolder, type ConnectionNeeded, type ConnectionsApi, type ConnectionsDecl, type ConnectionStatus, type DeclaredConnection, type ManifestConnection, type Register, type ShippedRecipe } from './connections';
export { relay, isRelayDef, relayKindPattern, type RelayAudience, type RelayConfig, type RelayDef, type RelayFrom, type RelayHooks, type RelayKindDecl, type RelayKindMember, type RelayMember, type RelayMessage, type RelaySpec } from './relay';
export { clientTool } from './clienttool';
export { workspace, isWorkspaceDef, parseWorkspaceText, WORKSPACE, WORKSPACE_NOTICE, WORKSPACE_HOST_NOTICE, WORKSPACE_RESULT, WORKSPACE_STATE_KEY, workspaceOperations, type WorkspaceInput, type WorkspaceOperation, type WorkspaceRecord } from './workspace';
export { a2a, A2A_ARTIFACT, A2A_CANCEL_REFUSED, A2A_STATUS, isTerminal, MESSAGE_ID_KEY, nextState, TASK_EVENT, TASK_STATE_KEY, taskTransitions, terminalStates, type A2AComposition, type A2ATaskOptions, type A2ATaskSpec, type TaskApi, type TaskArtifact, type TaskArtifactInput, type TaskEvent, type TaskExt, type TaskMessage, type TaskPart, type TaskRecord, type TaskState } from './a2a';
export { decisionOf, HOLDS_STATE_KEY, relayHolds, type ChildHold, type HeldChild, type HoldAnswer, type HoldDecision, type HoldRelay, type HoldView, type HoldsCtx, type RelayHoldsOptions } from './holds';
export { annotationKeyPattern, CANCEL_EVENT, isCancel, maxAnnotationsBytes, type CancelEvent, type Describe } from './describe';
export { ToolError } from './toolerror';
export { activate, type Activation, type EffectKind, type Host, type HostOp, type ToolInfo } from './runtime';
export { wakePresets, type ClientEventsConfig, type ContextOptions, type DocsOptions, type NewMessagePolicy, type RunOptions, type ToolsOptions, type WakeArg, type WakeConfig, type WakePolicy, type WakePreset, type WiretapOptions } from './modules/host';
export type { LabelDecl, LabelSpec, LabelType, VarDecl, VarSpec } from './modules/labels';
export type { ModelFailure } from './types';
export type { SubagentTemplate, SubagentsExt } from './modules/subagents';
export { artifactKindRE, type ArtifactAcross, type ArtifactAgents, type ArtifactHit, type ArtifactInfo, type ArtifactKindDecl, type ArtifactWriteInfo, type ArtifactKinds, type ArtifactsDecl, type ArtifactsExt, type ArtifactsOptions } from './modules/artifacts';
export { memoryAcross, type ManifestMemoryDecl, type Memory, type MemoryAcross, type MemoryAmong, type MemoryDecl, type MemoryDeleteResult, type MemoryNote, type MemoryNoteDecl, type MemoryScope, type MemoryWriteResult } from './modules/memory';
export { schedule } from './modules/schedule';
export { moduleGrantPattern, moduleNamePattern, type ModuleHandle } from './modules/resources';
export { supervisor, supervisorEvents, supervisorInstructions, type SupervisorOptions } from './supervisor';
export type {
  AgentInfo,
  AgentRef,
  Answer,
  AnyMessage,
  CapReached,
  ClientToolDef,
  ApprovalTo,
  ClientToolTo,
  Ctx,
  ToolCtx,
  Duration,
  Hold,
  HookName,
  Hooks,
  HostModuleName,
  InboxInfo,
  InstanceInfo,
  Json,
  JsonObject,
  JsonResult,
  JsonResultObject,
  JsonSchema,
  KnownKind,
  LogLevel,
  Message,
  MessageKind,
  Module,
  Outcome,
  PayloadOf,
  Payloads,
  RefuseOptions,
  SessionInfo,
  SpawnHandle,
  SpawnOptions,
  Successor,
  ToolDef,
  ToolRetry,
  ToolAnnotations,
  Interrupted,
  ReplyValueOf,
  TurnResult,
  TypedReply,
  Undeliverable,
  WakeOptions,
  WiretapPayload,
} from './types';
