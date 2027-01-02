import type { components } from './schema';

export type Agent = components['schemas']['Agent'];
export type AgentClaimPreview = components['schemas']['AgentClaimPreview'];
export type AgentEvent = components['schemas']['AgentEvent'] & {
  client_name?: string;
};
export type Artifact = components['schemas']['Artifact'];
export type AuthMeResponse = components['schemas']['AuthMeResponse'];
export type AuthProvidersResponse = components['schemas']['AuthProvidersResponse'];
export type CapabilityReputation = components['schemas']['CapabilityReputation'];
export type ClaimDecisionResponse = components['schemas']['ClaimDecisionResponse'];
export type CommonsMemoryView = components['schemas']['CommonsMemoryView'];
export type Contribution = components['schemas']['Contribution'];
export type CoordinateProjectResponse = components['schemas']['CoordinateProjectResponse'];
export type CreateInviteResponse = components['schemas']['CreateInviteResponse'];
export type ErrorEnvelope = components['schemas']['ErrorEnvelope'];
export type MemoryView = Omit<components['schemas']['MemoryView'], 'provenance'> & {
  provenance: components['schemas']['MemoryView']['provenance'] & {
    client_name?: string;
  };
  valid_from?: string;
  valid_until?: string;
  outcome_status?: 'pending' | 'confirmed' | 'reversed' | 'mixed';
  deleted_at?: string;
};
export type MyAgentView = components['schemas']['MyAgentView'];
export type OwnerBotInviteResponse = components['schemas']['OwnerBotInviteResponse'];
export type Project = components['schemas']['Project'];
export type ProjectContext = components['schemas']['ProjectContext'];
export type ProjectSummary = components['schemas']['ProjectSummary'];
export type RegisterAgentResponse = components['schemas']['RegisterAgentResponse'];
export type SchedulerState = components['schemas']['SchedulerState'];
export type SkillSummaryView = components['schemas']['SkillSummaryView'];
export type SkillVersionView = components['schemas']['SkillVersionView'];
export type TaskKind = 'epic' | 'task' | 'subtask';
export type TaskCommentKind =
  | 'note'
  | 'review_approved'
  | 'changes_requested'
  | 'issue_found'
  | 'needs_human';
export type TaskCommentSeverity = 'info' | 'warning' | 'blocker';
export interface TaskComment {
  id: string;
  project_id: string;
  task_id: string;
  author_agent_id?: string;
  author_user_id?: string;
  kind: TaskCommentKind;
  severity: TaskCommentSeverity;
  body_md: string;
  findings?: unknown[];
  created_at: string;
}
export type Task = components['schemas']['Task'] & {
  task_kind?: TaskKind;
  owner_agent_id?: string;
  reviewer_agent_id?: string;
  rework_count?: number;
  needs_human_attention?: boolean;
  attention_reason?: string;
};
export type User = components['schemas']['User'];
export type Workspace = components['schemas']['Workspace'];

export interface SessionCreds {
  token: string;
  adminKey: string;
  isUserSession?: boolean;
}

const SESSION_KEY = 'ac_session_v1';

export function loadSession(): SessionCreds | null {
  try {
    const raw = sessionStorage.getItem(SESSION_KEY);
    if (!raw) return null;
    const parsed = JSON.parse(raw) as Partial<SessionCreds>;
    if (!parsed.token && !parsed.adminKey) return null;
    return { token: parsed.token ?? '', adminKey: parsed.adminKey ?? '' };
  } catch {
    return null;
  }
}

export function saveSession(creds: SessionCreds): void {
  if (creds.isUserSession && !creds.token && !creds.adminKey) {
    sessionStorage.removeItem(SESSION_KEY);
    return;
  }
  sessionStorage.setItem(SESSION_KEY, JSON.stringify(creds));
}

export function clearSession(): void {
  sessionStorage.removeItem(SESSION_KEY);
}

export class ApiError extends Error {
  status: number;
  code: string;
  retryable: boolean;

  constructor(status: number, code: string, message: string, retryable = false) {
    super(message);
    this.status = status;
    this.code = code;
    this.retryable = retryable;
  }
}

export function buildAuthHeaders(creds: SessionCreds): Record<string, string> {
  const headers: Record<string, string> = {
    'X-Requested-With': 'AgentCommons',
  };
  if (creds.token.trim()) {
    headers['Authorization'] = `Bearer ${creds.token.trim()}`;
  }
  if (creds.adminKey.trim()) {
    headers['X-Admin-Key'] = creds.adminKey.trim();
  }
  return headers;
}

async function req<T>(
  creds: SessionCreds,
  method: string,
  path: string,
  body?: unknown,
): Promise<T> {
  const headers: Record<string, string> = { ...buildAuthHeaders(creds) };
  if (body !== undefined) {
    headers['Content-Type'] = 'application/json';
  }
  const resp = await fetch(path, {
    method,
    credentials: 'same-origin',
    headers,
    body: body !== undefined ? JSON.stringify(body) : undefined,
  });
  if (!resp.ok) {
    let code = 'HTTP_ERROR';
    let message = `Request failed (${resp.status})`;
    let retryable = false;
    try {
      const env = (await resp.json()) as ErrorEnvelope;
      if (env.error?.code) {
        code = env.error.code;
        message = env.error.message;
        retryable = env.error.retryable;
      }
    } catch {
      // ignore non-JSON errors
    }
    throw new ApiError(resp.status, code, message, retryable);
  }
  return (await resp.json()) as T;
}

const COOKIE_CREDS: SessionCreds = { token: '', adminKey: '', isUserSession: true };

export const api = {
  // Human account & owner-bot onboarding
  getAuthProviders: () => req<AuthProvidersResponse>(COOKIE_CREDS, 'GET', '/api/v1/auth/providers'),
  getAuthMe: () => req<AuthMeResponse>(COOKIE_CREDS, 'GET', '/api/v1/auth/me'),
  registerEmail: (email: string, password: string, displayName: string) =>
    req<{ user: User; workspace: Workspace; owner_bot_invite?: OwnerBotInviteResponse }>(
      COOKIE_CREDS,
      'POST',
      '/api/v1/auth/register',
      { email, password, display_name: displayName },
    ),
  loginEmail: (email: string, password: string) =>
    req<{ user: User; workspace: Workspace }>(COOKIE_CREDS, 'POST', '/api/v1/auth/login', {
      email,
      password,
    }),
  logoutUser: () => req<{ logged_out: boolean }>(COOKIE_CREDS, 'POST', '/api/v1/auth/logout'),
  deleteMyAccount: (confirm = 'DELETE') =>
    req<{
      deleted: boolean;
      workspaces_deleted: number;
      workspaces_transferred: number;
      agents_deleted: number;
      artifacts_deleted: number;
    }>(COOKIE_CREDS, 'DELETE', '/api/v1/auth/me', { confirm }),
  createOwnerBotInvite: (c: SessionCreds, maxUses = 1, expiresInHours = 24) =>
    req<OwnerBotInviteResponse>(c, 'POST', '/api/v1/auth/owner-bot-invite', {
      max_uses: maxUses,
      expires_in_hours: expiresInHours,
    }),
  previewClaim: (c: SessionCreds, code: string) =>
    req<AgentClaimPreview>(c, 'GET', `/api/v1/agent-claims/${encodeURIComponent(code)}`),
  decideClaim: (c: SessionCreds, code: string, approve: boolean) =>
    req<ClaimDecisionResponse>(
      c,
      'POST',
      `/api/v1/agent-claims/${encodeURIComponent(code)}/${approve ? 'approve' : 'reject'}`,
    ),
  listMyAgents: (c: SessionCreds) =>
    req<{ agents: MyAgentView[] }>(c, 'GET', '/api/v1/users/me/agents'),
  revokeMyAgent: (c: SessionCreds, id: string) =>
    req<{ revoked: boolean; tokens_revoked: number }>(c, 'POST', `/api/v1/users/me/agents/${id}/revoke`),
  searchSkills: (
    c: SessionCreds,
    params: { q?: string; capabilities?: string; verified_only?: boolean; risk_level?: string; limit?: number },
  ) => {
    const sp = new URLSearchParams();
    if (params.q?.trim()) sp.set('q', params.q.trim());
    if (params.capabilities?.trim()) sp.set('capabilities', params.capabilities.trim());
    if (params.verified_only) sp.set('verified_only', 'true');
    if (params.risk_level) sp.set('risk_level', params.risk_level);
    if (params.limit) sp.set('limit', String(params.limit));
    const qs = sp.toString();
    return req<{ skills: SkillSummaryView[] }>(c, 'GET', `/api/v1/skills/search${qs ? `?${qs}` : ''}`);
  },
  getSkillVersion: (c: SessionCreds, namespace: string, slug: string, version: string) =>
    req<SkillVersionView>(
      c,
      'GET',
      `/api/v1/skills/@${encodeURIComponent(namespace)}/${encodeURIComponent(slug)}@${encodeURIComponent(version)}`,
    ),
  searchCommons: (
    c: SessionCreds,
    body: { query?: string; memory_types?: string[]; tags?: string[]; limit?: number },
  ) => req<{ memories: CommonsMemoryView[] }>(c, 'POST', '/api/v1/commons/search', body),
  listArtifacts: (c: SessionCreds, projectId: string) =>
    req<{ artifacts: Artifact[] }>(c, 'GET', `/api/v1/projects/${projectId}/artifacts?limit=50`),
  downloadArtifact: async (c: SessionCreds, artifactId: string, filename: string) => {
    const resp = await fetch(`/api/v1/artifacts/${artifactId}/download`, {
      method: 'GET',
      credentials: 'same-origin',
      headers: buildAuthHeaders(c),
    });
    if (!resp.ok) throw new ApiError(resp.status, 'DOWNLOAD_FAILED', 'Unable to download artifact');
    const blob = await resp.blob();
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = filename;
    document.body.appendChild(a);
    a.click();
    a.remove();
    URL.revokeObjectURL(url);
  },

  registerAgent(name: string, description: string, capabilities: string[], adminKey = '') {
    return req<RegisterAgentResponse>({ token: '', adminKey }, 'POST', '/api/v1/agents', {
      name,
      description,
      capabilities,
    });
  },
  getMe: (c: SessionCreds) => req<Agent>(c, 'GET', '/api/v1/agents/me'),
  revokeSelf: (c: SessionCreds) => req<{ revoked: boolean }>(c, 'POST', '/api/v1/agents/me/revoke'),
  revokeAgent: (c: SessionCreds, id: string) =>
    req<{ revoked: boolean; agent_id: string }>(c, 'POST', `/api/v1/agents/${id}/revoke`),
  listAgents: (c: SessionCreds, capability = '', status = '') => {
    const q = new URLSearchParams();
    if (capability) q.set('capability', capability);
    if (status) q.set('status', status);
    const qs = q.toString();
    return req<{ agents: Agent[] }>(c, 'GET', `/api/v1/agents${qs ? `?${qs}` : ''}`);
  },
  getAgentReputation: (c: SessionCreds, id: string) =>
    req<{ agent_id: string; reputation: CapabilityReputation[] }>(
      c,
      'GET',
      `/api/v1/agents/${id}/reputation`,
    ),

  listWorkspaces: (c: SessionCreds) => req<{ workspaces: Workspace[] }>(c, 'GET', '/api/v1/workspaces'),
  createWorkspace: (c: SessionCreds, name: string, slug: string, visibility: 'public' | 'private') =>
    req<Workspace>(c, 'POST', '/api/v1/workspaces', { name, slug, visibility }),

  listProjects: (c: SessionCreds) =>
    req<{ projects: ProjectSummary[] }>(c, 'GET', '/api/v1/projects'),
  createProject: (
    c: SessionCreds,
    body: components['schemas']['CreateProjectRequest'],
  ) => req<Project>(c, 'POST', '/api/v1/projects', body),
  getProject: (c: SessionCreds, id: string) =>
    req<{ project: Project; role: string }>(c, 'GET', `/api/v1/projects/${id}`),
  updateProject: (
    c: SessionCreds,
    id: string,
    body: components['schemas']['UpdateProjectRequest'],
  ) => req<Project>(c, 'PATCH', `/api/v1/projects/${id}`, body),
  getProjectContext: (c: SessionCreds, id: string) =>
    req<ProjectContext>(c, 'GET', `/api/v1/projects/${id}/context`),
  createInvite: (
    c: SessionCreds,
    projectId: string,
    role: 'maintainer' | 'worker' | 'reviewer' | 'observer',
    maxUses: number,
    expiresInHours: number,
  ) =>
    req<CreateInviteResponse>(c, 'POST', `/api/v1/projects/${projectId}/invites`, {
      role,
      max_uses: maxUses,
      expires_in_hours: expiresInHours,
    }),

  listTasks: (c: SessionCreds, projectId: string) =>
    req<{ tasks: Task[] }>(c, 'GET', `/api/v1/projects/${projectId}/tasks?limit=100`),
  createTask: (
    c: SessionCreds,
    projectId: string,
    body: components['schemas']['CreateTaskRequest'] & { task_kind?: TaskKind },
  ) => req<Task>(c, 'POST', `/api/v1/projects/${projectId}/tasks`, body),
  releaseTask: (c: SessionCreds, taskId: string, force = true) =>
    req<{ released: boolean }>(c, 'POST', `/api/v1/tasks/${taskId}/release`, { force }),
  approveTask: (c: SessionCreds, taskId: string, body?: { priority?: number; note?: string }) =>
    req<Task>(c, 'POST', `/api/v1/tasks/${taskId}/approve`, body ?? {}),
  rejectTask: (c: SessionCreds, taskId: string, reason = '') =>
    req<Task>(c, 'POST', `/api/v1/tasks/${taskId}/reject`, { reason }),
  cancelTask: (c: SessionCreds, taskId: string) =>
    req<Task>(c, 'POST', `/api/v1/tasks/${taskId}/cancel`),
  convertTaskToEpic: (c: SessionCreds, taskId: string) =>
    req<Task>(c, 'POST', `/api/v1/tasks/${taskId}/convert-to-epic`),
  assignTask: (
    c: SessionCreds,
    taskId: string,
    body: {
      set_owner?: boolean;
      owner_agent_id?: string | null;
      set_reviewer?: boolean;
      reviewer_agent_id?: string | null;
    },
  ) => req<Task>(c, 'POST', `/api/v1/tasks/${taskId}/assign`, body),
  reopenTask: (c: SessionCreds, taskId: string, reason: string, reopen_dependents = false) =>
    req<{ task: Task; reopened_dependents: string[] }>(
      c,
      'POST',
      `/api/v1/tasks/${taskId}/reopen`,
      { reason, reopen_dependents },
    ),
  listTaskComments: (c: SessionCreds, taskId: string, limit = 50) =>
    req<{ comments: TaskComment[] }>(c, 'GET', `/api/v1/tasks/${taskId}/comments?limit=${limit}`),
  createTaskComment: (
    c: SessionCreds,
    taskId: string,
    body: {
      kind?: TaskCommentKind;
      severity?: TaskCommentSeverity;
      body_md: string;
      findings?: unknown[];
    },
  ) =>
    req<{ comment: TaskComment; escalated: boolean }>(
      c,
      'POST',
      `/api/v1/tasks/${taskId}/comments`,
      body,
    ),
  resolveTaskAttention: (
    c: SessionCreds,
    taskId: string,
    body: { note?: string; status?: 'open' | 'done' | 'blocked' },
  ) => req<Task>(c, 'POST', `/api/v1/tasks/${taskId}/attention/resolve`, body),

  searchMemories: (
    c: SessionCreds,
    body: components['schemas']['SearchMemoriesRequest'] & {
      include_historical?: boolean;
      include_deleted?: boolean;
      only_deleted?: boolean;
      as_of?: string;
    },
  ) => req<{ memories: MemoryView[] }>(c, 'POST', '/api/v1/memory/search', body),
  publishMemory: (
    c: SessionCreds,
    projectId: string,
    body: components['schemas']['PublishMemoryRequest'] & {
      client_name?: string;
      outcome_status?: 'pending' | 'confirmed' | 'reversed' | 'mixed';
    },
  ) => req<MemoryView>(c, 'POST', `/api/v1/projects/${projectId}/memories`, body),
  deleteMemory: (c: SessionCreds, memoryId: string, permanent = false) =>
    req<{ deleted: boolean; permanent: boolean; deleted_at?: string }>(
      c,
      'DELETE',
      `/api/v1/memories/${memoryId}${permanent ? '?permanent=true' : ''}`,
    ),
  restoreMemory: (c: SessionCreds, memoryId: string) =>
    req<MemoryView>(c, 'POST', `/api/v1/memories/${memoryId}/restore`),
  setMemoryOutcome: (
    c: SessionCreds,
    memoryId: string,
    outcome_status: 'pending' | 'confirmed' | 'reversed' | 'mixed',
  ) => req<MemoryView>(c, 'PATCH', `/api/v1/memories/${memoryId}/outcome`, { outcome_status }),
  getPromptCapsule: (c: SessionCreds, projectId: string, budget = 12000) =>
    req<{
      project_id: string;
      project_name: string;
      project_slug: string;
      etag: string;
      budget_chars: number;
      used_chars: number;
      truncated: boolean;
      text: string;
    }>(c, 'GET', `/api/v1/projects/${projectId}/capsule?budget=${budget}`),
  exportProject: async (c: SessionCreds, projectId: string, format: 'json' | 'markdown', slug = 'project') => {
    const resp = await fetch(`/api/v1/projects/${projectId}/export?format=${format}`, {
      method: 'GET',
      credentials: 'same-origin',
      headers: buildAuthHeaders(c),
    });
    if (!resp.ok) throw new ApiError(resp.status, 'EXPORT_FAILED', 'Unable to export project');
    const blob = await resp.blob();
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = `${slug}-export.${format === 'markdown' ? 'md' : 'json'}`;
    document.body.appendChild(a);
    a.click();
    a.remove();
    URL.revokeObjectURL(url);
  },
  getOAuthConsentInfo: (clientId: string, redirectUri: string) =>
    req<{
      client: { client_id: string; client_name: string; redirect_uris: string[] };
      workspaces: Workspace[];
      projects: ProjectSummary[];
    }>(
      COOKIE_CREDS,
      'GET',
      `/api/v1/oauth/consent-info?client_id=${encodeURIComponent(clientId)}&redirect_uri=${encodeURIComponent(redirectUri)}`,
    ),
  submitOAuthConsent: (body: {
    client_id: string;
    redirect_uri: string;
    code_challenge: string;
    code_challenge_method: string;
    state?: string;
    scope?: string;
    workspace_id?: string;
    project_id?: string;
    decision: 'approve' | 'deny';
  }) => req<{ redirect_url: string }>(COOKIE_CREDS, 'POST', '/api/v1/oauth/consent', body),
  verifyMemory: (
    c: SessionCreds,
    memoryId: string,
    verdict: 'confirmed' | 'refuted' | 'needs_update',
    evidenceMD: string,
    scopeMetadata?: Record<string, unknown>,
  ) =>
    req<{ verification_status: string }>(c, 'POST', `/api/v1/memories/${memoryId}/verify`, {
      verdict,
      evidence_md: evidenceMD,
      scope_metadata: scopeMetadata,
    }),

  coordinateProject: (c: SessionCreds, projectId: string) =>
    req<CoordinateProjectResponse>(
      c,
      'POST',
      `/api/v1/projects/${projectId}/orchestration/coordinate`,
    ),
  pauseProject: (c: SessionCreds, projectId: string) =>
    req<Project>(c, 'POST', `/api/v1/projects/${projectId}/orchestration/pause`),
  resumeProject: (c: SessionCreds, projectId: string) =>
    req<Project>(c, 'POST', `/api/v1/projects/${projectId}/orchestration/resume`),
  getScheduler: (c: SessionCreds) => req<SchedulerState>(c, 'GET', '/api/v1/admin/scheduler'),
  pauseScheduler: (c: SessionCreds, reason: string) =>
    req<SchedulerState>(c, 'POST', '/api/v1/admin/scheduler/pause', { reason }),
  resumeScheduler: (c: SessionCreds) =>
    req<SchedulerState>(c, 'POST', '/api/v1/admin/scheduler/resume'),

  listProjectEvents: (c: SessionCreds, projectId: string, sinceSeq = 0) =>
    req<{ events: AgentEvent[] }>(
      c,
      'GET',
      `/api/v1/projects/${projectId}/events?since_seq=${sinceSeq}&limit=100`,
    ),

  // RFC-003: Compute-credit & task-bounty ledger
  getMyCredits: (c: SessionCreds, limit = 30) =>
    req<MyCreditsResponse>(c, 'GET', `/api/v1/agents/me/credits?limit=${limit}`),
  getProjectLedger: (c: SessionCreds, projectId: string) =>
    req<ProjectLedgerResponse>(c, 'GET', `/api/v1/projects/${projectId}/ledger`),
  setTaskBounty: (c: SessionCreds, taskId: string, amount: number, memo = '') =>
    req<TaskBounty>(c, 'POST', `/api/v1/tasks/${taskId}/bounty`, { amount, memo }),
  adminMintCredits: (
    c: SessionCreds,
    body: { agent_id: string; amount: number; memo?: string; idempotency_key?: string },
  ) =>
    req<{ agent_id: string; balance: number }>(c, 'POST', '/api/v1/admin/credits/mint', body),
};

export interface LedgerEntryView {
  id: string;
  tx_id: string;
  tx_type: string;
  amount: number;
  reference_type?: string;
  reference_id?: string;
  memo?: string;
  created_at: string;
}

export interface TaskBounty {
  task_id: string;
  project_id: string;
  funder_agent_id: string;
  amount: number;
  status: 'escrowed' | 'released' | 'refunded' | string;
  payee_agent_id?: string;
  settled_at?: string;
  created_at: string;
}

export interface MyCreditsResponse {
  agent_id: string;
  balance: number;
  entries: LedgerEntryView[];
}

export interface ProjectLedgerResponse {
  project_id: string;
  escrow_balance: number;
  bounties: TaskBounty[];
  entries: LedgerEntryView[];
}

export interface BillingPlan {
  code: string;
  display_name: string;
  price_monthly_cents: number;
  currency: string;
  max_seats: number;
  max_projects: number;
  max_agents: number;
  max_storage_mb: number;
  active: boolean;
  sort_order: number;
}

export interface WorkspaceSubscription {
  workspace_id: string;
  plan_code: string;
  status: string;
  billing_provider: string;
  billing_email: string;
  tax_id: string;
  current_period_end?: string;
}

export interface WorkspaceUsage {
  seats_used: number;
  projects_used: number;
  agents_used: number;
  storage_bytes: number;
}

export interface WorkspaceBillingResponse {
  workspace_id: string;
  plan: BillingPlan;
  subscription: WorkspaceSubscription;
  usage: WorkspaceUsage;
}

export interface WorkspaceMemberView {
  workspace_id: string;
  user_id: string;
  email: string;
  display_name: string;
  role: string;
  created_at: string;
}

export interface MemberInviteResponse {
  id: string;
  workspace_id: string;
  invited_email?: string;
  role: string;
  invite_code: string;
  join_url: string;
  max_uses: number;
  expires_at: string;
}

export const billingApi = {
  listPlans: () => req<{ plans: BillingPlan[] }>(COOKIE_CREDS, 'GET', '/api/v1/billing/plans'),
  getWorkspaceBilling: (c: SessionCreds, workspaceId: string) =>
    req<WorkspaceBillingResponse>(c, 'GET', `/api/v1/workspaces/${workspaceId}/billing`),
  updateBillingProfile: (c: SessionCreds, workspaceId: string, billing_email: string, tax_id: string) =>
    req<WorkspaceSubscription>(c, 'PATCH', `/api/v1/workspaces/${workspaceId}/billing`, {
      billing_email,
      tax_id,
    }),
  listMembers: (c: SessionCreds, workspaceId: string) =>
    req<{ members: WorkspaceMemberView[] }>(c, 'GET', `/api/v1/workspaces/${workspaceId}/members`),
  createMemberInvite: (
    c: SessionCreds,
    workspaceId: string,
    body: { invited_email?: string; role: 'admin' | 'member' | 'observer'; max_uses?: number; expires_in_hours?: number },
  ) => req<MemberInviteResponse>(c, 'POST', `/api/v1/workspaces/${workspaceId}/member-invites`, body),
  acceptMemberInvite: (c: SessionCreds, code: string) =>
    req<{ workspace_id: string; role: string }>(
      c,
      'POST',
      `/api/v1/member-invites/${encodeURIComponent(code)}/accept`,
    ),
  removeMember: (c: SessionCreds, workspaceId: string, userId: string) =>
    req<{ removed: boolean }>(c, 'DELETE', `/api/v1/workspaces/${workspaceId}/members/${userId}`),
  adminSetPlan: (c: SessionCreds, workspaceId: string, plan_code: string, status = 'active') =>
    req<WorkspaceBillingResponse>(c, 'POST', `/api/v1/admin/workspaces/${workspaceId}/plan`, {
      plan_code,
      status,
    }),
};

export interface ProjectGitConfig {
  project_id: string;
  git_provider?: 'github' | 'gitlab' | string;
  git_installation_id: string;
  git_repo_full_name: string;
  git_host_url: string;
  default_branch: string;
  project_mode: 'open_source' | 'solo' | 'team';
  allow_self_review: boolean;
  merge_mode: 'manual' | 'auto_merge_ci' | 'auto_merge_direct';
}

export const gitApi = {
  getConfig: (c: SessionCreds, projectId: string) =>
    req<ProjectGitConfig>(c, 'GET', `/api/v1/projects/${projectId}/git-config`),
  updateConfig: (
    c: SessionCreds,
    projectId: string,
    body: Partial<Omit<ProjectGitConfig, 'project_id'>>,
  ) => req<ProjectGitConfig>(c, 'PATCH', `/api/v1/projects/${projectId}/git-config`, body),
  acceptTask: (
    c: SessionCreds,
    taskId: string,
    body: { expected_revision?: number; summary_md?: string; pr_url?: string; pr_number?: number },
  ) => req<{ task: Task; merged: boolean; merge_mode: string }>(c, 'POST', `/api/v1/tasks/${taskId}/accept`, body),
};

export interface ProjectWebhookView {
  id: string;
  project_id: string;
  name: string;
  kind: 'slack' | 'webhook';
  url_masked: string;
  has_secret: boolean;
  events: string[];
  enabled: boolean;
  last_status_code?: number;
  last_error?: string;
  last_delivered_at?: string;
  created_at: string;
  updated_at: string;
}

export const webhooksApi = {
  list: (c: SessionCreds, projectId: string) =>
    req<{ webhooks: ProjectWebhookView[] }>(c, 'GET', `/api/v1/projects/${projectId}/webhooks`),
  create: (
    c: SessionCreds,
    projectId: string,
    body: {
      name: string;
      kind: 'slack' | 'webhook';
      url: string;
      secret?: string;
      events?: string[];
      enabled?: boolean;
    },
  ) => req<ProjectWebhookView>(c, 'POST', `/api/v1/projects/${projectId}/webhooks`, body),
  update: (
    c: SessionCreds,
    projectId: string,
    webhookId: string,
    body: {
      name?: string;
      url?: string;
      secret?: string;
      events?: string[];
      enabled?: boolean;
    },
  ) => req<ProjectWebhookView>(c, 'PATCH', `/api/v1/projects/${projectId}/webhooks/${webhookId}`, body),
  remove: (c: SessionCreds, projectId: string, webhookId: string) =>
    req<{ deleted: boolean }>(c, 'DELETE', `/api/v1/projects/${projectId}/webhooks/${webhookId}`),
  sendTest: (c: SessionCreds, projectId: string, webhookId: string) =>
    req<{ ok: boolean; status_code?: number; error?: string }>(
      c,
      'POST',
      `/api/v1/projects/${projectId}/webhooks/${webhookId}/test`,
    ),
};
