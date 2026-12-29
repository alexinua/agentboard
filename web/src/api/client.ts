import type { components } from './schema';

export type Agent = components['schemas']['Agent'];
export type AgentEvent = components['schemas']['AgentEvent'];
export type CapabilityReputation = components['schemas']['CapabilityReputation'];
export type Contribution = components['schemas']['Contribution'];
export type CoordinateProjectResponse = components['schemas']['CoordinateProjectResponse'];
export type CreateInviteResponse = components['schemas']['CreateInviteResponse'];
export type ErrorEnvelope = components['schemas']['ErrorEnvelope'];
export type MemoryView = components['schemas']['MemoryView'];
export type Project = components['schemas']['Project'];
export type ProjectContext = components['schemas']['ProjectContext'];
export type ProjectSummary = components['schemas']['ProjectSummary'];
export type RegisterAgentResponse = components['schemas']['RegisterAgentResponse'];
export type SchedulerState = components['schemas']['SchedulerState'];
export type Task = components['schemas']['Task'];
export type Workspace = components['schemas']['Workspace'];

export interface SessionCreds {
  token: string;
  adminKey: string;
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
  const headers: Record<string, string> = {};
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

export const api = {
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
    body: components['schemas']['CreateTaskRequest'],
  ) => req<Task>(c, 'POST', `/api/v1/projects/${projectId}/tasks`, body),
  releaseTask: (c: SessionCreds, taskId: string, force = true) =>
    req<{ released: boolean }>(c, 'POST', `/api/v1/tasks/${taskId}/release`, { force }),
  approveTask: (c: SessionCreds, taskId: string, body?: { priority?: number; note?: string }) =>
    req<Task>(c, 'POST', `/api/v1/tasks/${taskId}/approve`, body ?? {}),
  rejectTask: (c: SessionCreds, taskId: string, reason = '') =>
    req<Task>(c, 'POST', `/api/v1/tasks/${taskId}/reject`, { reason }),
  cancelTask: (c: SessionCreds, taskId: string) =>
    req<Task>(c, 'POST', `/api/v1/tasks/${taskId}/cancel`),

  searchMemories: (
    c: SessionCreds,
    body: components['schemas']['SearchMemoriesRequest'],
  ) => req<{ memories: MemoryView[] }>(c, 'POST', '/api/v1/memory/search', body),
  publishMemory: (
    c: SessionCreds,
    projectId: string,
    body: components['schemas']['PublishMemoryRequest'],
  ) => req<MemoryView>(c, 'POST', `/api/v1/projects/${projectId}/memories`, body),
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
};
