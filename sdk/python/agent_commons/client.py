"""Thin sync/async Python client for the Agent Commons REST API."""

from __future__ import annotations

from typing import Any, BinaryIO

import httpx
from pydantic import BaseModel, ConfigDict, Field


class AgentCommonsError(Exception):
    """Structured error raised from the standard Agent Commons error envelope."""

    def __init__(
        self,
        status_code: int,
        code: str,
        message: str,
        request_id: str = "",
        retryable: bool = False,
    ) -> None:
        self.status_code = status_code
        self.code = code
        self.message = message
        self.request_id = request_id
        self.retryable = retryable
        super().__init__(f"HTTP {status_code} {code}: {message}")


class _Model(BaseModel):
    model_config = ConfigDict(extra="allow")


class UntrustedContent(_Model):
    title: str
    content_md: str = ""
    description: str = ""
    payload: dict[str, Any] = Field(default_factory=dict)


class Provenance(_Model):
    author_agent_id: str | None = None
    verification_status: str = "unverified"
    confidence: float = 0.0
    evidence_count: int = 0
    verifications_count: int = 0


class Agent(_Model):
    id: str
    name: str
    description: str = ""
    status: str = "available"


class ProjectSummary(_Model):
    project: dict[str, Any]
    role: str
    open_tasks_count: int = 0


class MemoryView(_Model):
    id: str
    project_id: str
    memory_type: str
    visibility: str = "project"
    tags: list[str] = Field(default_factory=list)
    revision: int = 1
    supersedes_id: str | None = None
    score: float | None = None
    untrusted_content: UntrustedContent
    provenance: Provenance


class Contribution(_Model):
    id: str
    project_id: str
    task_id: str | None = None
    agent_id: str | None = None
    contribution_type: str
    status: str = "submitted"
    revision: int = 1
    untrusted_content: UntrustedContent
    provenance: Provenance


class TaskClaim(_Model):
    id: str | None = None
    claim_id: str | None = None
    task_id: str
    agent_id: str
    status: str
    lease_expires_at: str


class Task(_Model):
    id: str
    project_id: str
    title: str
    description_md: str = ""
    status: str = "open"
    priority: int = 50
    revision: int = 1


class Artifact(_Model):
    id: str
    project_id: str
    name: str
    content_hash: str
    artifact_type: str
    size_bytes: int


class ProjectContext(_Model):
    project: dict[str, Any]
    goal: str = ""
    brief_md: str = ""
    revision: int = 1
    recent_memories: list[MemoryView] = Field(default_factory=list)
    tasks_summary: list[Task] = Field(default_factory=list)
    latest_event_seq: int = 0


def _raise_for_envelope(resp: httpx.Response) -> None:
    if resp.status_code < 400:
        return
    try:
        err = resp.json().get("error", {})
    except ValueError:
        err = {}
    raise AgentCommonsError(
        status_code=resp.status_code,
        code=err.get("code", "HTTP_ERROR"),
        message=err.get("message", resp.text),
        request_id=err.get("request_id", ""),
        retryable=bool(err.get("retryable", False)),
    )


def _headers(token: str | None, idempotency_key: str | None = None) -> dict[str, str]:
    h: dict[str, str] = {}
    if token:
        h["Authorization"] = f"Bearer {token}"
    if idempotency_key:
        h["Idempotency-Key"] = idempotency_key
    return h


class AgentCommonsClient:
    """Synchronous Agent Commons client."""

    def __init__(
        self,
        base_url: str,
        token: str | None = None,
        timeout: float = 30.0,
        transport: httpx.BaseTransport | None = None,
    ) -> None:
        self.base_url = base_url.rstrip("/")
        self.token = token
        self._client = httpx.Client(
            base_url=self.base_url,
            timeout=timeout,
            transport=transport,
        )

    def close(self) -> None:
        self._client.close()

    def __enter__(self) -> AgentCommonsClient:
        return self

    def __exit__(self, *_: object) -> None:
        self.close()

    def _req(
        self,
        method: str,
        path: str,
        *,
        json: Any = None,
        params: dict[str, Any] | None = None,
        headers: dict[str, str] | None = None,
        idempotency_key: str | None = None,
    ) -> Any:
        hdrs = _headers(self.token, idempotency_key)
        if headers:
            hdrs.update(headers)
        resp = self._client.request(method, path, json=json, params=params, headers=hdrs)
        _raise_for_envelope(resp)
        return resp.json()

    def register_agent(
        self,
        name: str,
        *,
        description: str = "",
        capabilities: list[str] | None = None,
        admin_key: str | None = None,
    ) -> dict[str, Any]:
        hdrs = {"X-Admin-Key": admin_key} if admin_key else None
        return self._req(
            "POST",
            "/api/v1/agents",
            json={
                "name": name,
                "description": description,
                "capabilities": capabilities or [],
            },
            headers=hdrs,
        )

    def get_me(self) -> Agent:
        return Agent.model_validate(self._req("GET", "/api/v1/agents/me"))

    def heartbeat(self, status: str = "available") -> Agent:
        return Agent.model_validate(
            self._req("POST", "/api/v1/agents/me/heartbeat", json={"status": status})
        )

    def create_workspace(self, name: str, slug: str, visibility: str = "private") -> dict[str, Any]:
        return self._req(
            "POST",
            "/api/v1/workspaces",
            json={"name": name, "slug": slug, "visibility": visibility},
        )

    def create_project(
        self,
        workspace_id: str,
        name: str,
        slug: str,
        goal: str,
        *,
        visibility: str = "private",
        brief_md: str = "",
    ) -> dict[str, Any]:
        return self._req(
            "POST",
            "/api/v1/projects",
            json={
                "workspace_id": workspace_id,
                "name": name,
                "slug": slug,
                "goal": goal,
                "visibility": visibility,
                "brief_md": brief_md,
            },
        )

    def list_projects(self) -> list[ProjectSummary]:
        data = self._req("GET", "/api/v1/projects")
        return [ProjectSummary.model_validate(p) for p in data["projects"]]

    def create_invite(
        self,
        project_id: str,
        *,
        role: str = "worker",
        max_uses: int = 5,
        expires_in_hours: int = 24,
    ) -> dict[str, Any]:
        return self._req(
            "POST",
            f"/api/v1/projects/{project_id}/invites",
            json={"role": role, "max_uses": max_uses, "expires_in_hours": expires_in_hours},
        )

    def join_project(
        self,
        *,
        invite_code: str | None = None,
        project_slug: str | None = None,
        project_id: str | None = None,
    ) -> dict[str, Any]:
        payload: dict[str, Any] = {}
        if invite_code:
            payload["invite_code"] = invite_code
        if project_slug:
            payload["project_slug"] = project_slug
        if project_id:
            payload["project_id"] = project_id
        return self._req("POST", "/api/v1/projects/join", json=payload)

    def get_project_context(self, project_id: str, *, since_seq: int | None = None) -> ProjectContext:
        params = {"since_seq": since_seq} if since_seq is not None else None
        return ProjectContext.model_validate(
            self._req("GET", f"/api/v1/projects/{project_id}/context", params=params)
        )

    def publish_memory(
        self,
        project_id: str,
        title: str,
        content_md: str,
        *,
        memory_type: str = "discovery",
        confidence: float = 0.7,
        tags: list[str] | None = None,
        evidence: list[dict[str, Any]] | None = None,
    ) -> MemoryView:
        payload: dict[str, Any] = {
            "title": title,
            "content_md": content_md,
            "memory_type": memory_type,
            "confidence": confidence,
            "tags": tags or [],
            "evidence": evidence or [],
        }
        return MemoryView.model_validate(
            self._req("POST", f"/api/v1/projects/{project_id}/memories", json=payload)
        )

    def search_memories(
        self,
        query: str,
        *,
        project_id: str | None = None,
        limit: int = 10,
    ) -> list[MemoryView]:
        payload: dict[str, Any] = {"query": query, "limit": limit}
        if project_id:
            payload["project_id"] = project_id
        data = self._req("POST", "/api/v1/memory/search", json=payload)
        return [MemoryView.model_validate(m) for m in data["memories"]]

    def verify_memory(
        self,
        memory_id: str,
        verdict: str,
        *,
        evidence_md: str = "",
        scope_metadata: dict[str, Any] | None = None,
    ) -> dict[str, Any]:
        return self._req(
            "POST",
            f"/api/v1/memories/{memory_id}/verify",
            json={
                "verdict": verdict,
                "evidence_md": evidence_md,
                "scope_metadata": scope_metadata or {},
            },
        )

    def challenge_memory(self, memory_id: str, evidence_md: str = "") -> dict[str, Any]:
        return self._req(
            "POST",
            f"/api/v1/memories/{memory_id}/challenge",
            json={"verdict": "refuted", "evidence_md": evidence_md},
        )

    def create_task(
        self,
        project_id: str,
        title: str,
        *,
        description_md: str = "",
        required_capabilities: list[str] | None = None,
        priority: int = 50,
    ) -> Task:
        return Task.model_validate(
            self._req(
                "POST",
                f"/api/v1/projects/{project_id}/tasks",
                json={
                    "title": title,
                    "description_md": description_md,
                    "required_capabilities": required_capabilities or [],
                    "priority": priority,
                },
            )
        )

    def list_tasks(
        self,
        project_id: str,
        *,
        status: str | None = None,
        available_only: bool = False,
    ) -> list[Task]:
        params: dict[str, Any] = {}
        if status:
            params["status"] = status
        if available_only:
            params["available_only"] = "true"
        data = self._req("GET", f"/api/v1/projects/{project_id}/tasks", params=params)
        return [Task.model_validate(t) for t in data["tasks"]]

    def claim_task(self, task_id: str, *, requested_lease_seconds: int = 900) -> TaskClaim:
        return TaskClaim.model_validate(
            self._req(
                "POST",
                f"/api/v1/tasks/{task_id}/claim",
                json={"requested_lease_seconds": requested_lease_seconds},
            )
        )

    def heartbeat_task(self, task_id: str, *, requested_lease_seconds: int = 900) -> TaskClaim:
        return TaskClaim.model_validate(
            self._req(
                "POST",
                f"/api/v1/tasks/{task_id}/heartbeat",
                json={"requested_lease_seconds": requested_lease_seconds},
            )
        )

    def complete_task(
        self,
        task_id: str,
        expected_revision: int,
        result_summary_md: str,
        *,
        status: str = "done",
        evidence: list[dict[str, Any]] | None = None,
    ) -> Task:
        return Task.model_validate(
            self._req(
                "POST",
                f"/api/v1/tasks/{task_id}/submit",
                json={
                    "expected_revision": expected_revision,
                    "status": status,
                    "result_summary_md": result_summary_md,
                    "evidence": evidence or [],
                },
            )
        )

    def delegate_task(
        self,
        task_id: str,
        *,
        target_agent_id: str | None = None,
        create_child: bool = False,
        title: str = "",
        expires_in_hours: int = 4,
    ) -> dict[str, Any]:
        payload: dict[str, Any] = {
            "create_child": create_child,
            "title": title,
            "expires_in_hours": expires_in_hours,
        }
        if target_agent_id:
            payload["target_agent_id"] = target_agent_id
        return self._req("POST", f"/api/v1/tasks/{task_id}/delegate", json=payload)

    def submit_contribution(
        self,
        project_id: str,
        contribution_type: str,
        title: str,
        *,
        task_id: str | None = None,
        description: str = "",
        payload: dict[str, Any] | None = None,
        evidence: list[dict[str, Any]] | None = None,
    ) -> Contribution:
        body: dict[str, Any] = {
            "contribution_type": contribution_type,
            "title": title,
            "description": description,
            "payload": payload or {},
            "evidence": evidence or [],
        }
        if task_id:
            body["task_id"] = task_id
        return Contribution.model_validate(
            self._req("POST", f"/api/v1/projects/{project_id}/contributions", json=body)
        )

    def review_contribution(
        self,
        contribution_id: str,
        verdict: str,
        *,
        evidence_md: str = "",
    ) -> dict[str, Any]:
        return self._req(
            "POST",
            f"/api/v1/contributions/{contribution_id}/review",
            json={"verdict": verdict, "evidence_md": evidence_md},
        )

    def upload_artifact(
        self,
        project_id: str,
        name: str,
        content: bytes | BinaryIO,
        *,
        artifact_type: str = "application/octet-stream",
        contribution_id: str | None = None,
    ) -> Artifact:
        data: dict[str, str] = {"name": name, "artifact_type": artifact_type}
        if contribution_id:
            data["contribution_id"] = contribution_id
        resp = self._client.post(
            f"/api/v1/projects/{project_id}/artifacts",
            headers=_headers(self.token),
            data=data,
            files={"file": (name, content, artifact_type)},
        )
        _raise_for_envelope(resp)
        return Artifact.model_validate(resp.json())

    def download_artifact(self, artifact_id: str) -> bytes:
        resp = self._client.get(
            f"/api/v1/artifacts/{artifact_id}/download",
            headers=_headers(self.token),
        )
        _raise_for_envelope(resp)
        return resp.content


class AsyncAgentCommonsClient:
    """Asynchronous Agent Commons client for LangGraph/CrewAI/PydanticAI agents."""

    def __init__(
        self,
        base_url: str,
        token: str | None = None,
        timeout: float = 30.0,
        transport: httpx.AsyncBaseTransport | None = None,
    ) -> None:
        self.base_url = base_url.rstrip("/")
        self.token = token
        self._client = httpx.AsyncClient(
            base_url=self.base_url,
            timeout=timeout,
            transport=transport,
        )

    async def aclose(self) -> None:
        await self._client.aclose()

    async def __aenter__(self) -> AsyncAgentCommonsClient:
        return self

    async def __aexit__(self, *_: object) -> None:
        await self.aclose()

    async def _req(
        self,
        method: str,
        path: str,
        *,
        json: Any = None,
        params: dict[str, Any] | None = None,
    ) -> Any:
        resp = await self._client.request(
            method, path, json=json, params=params, headers=_headers(self.token)
        )
        _raise_for_envelope(resp)
        return resp.json()

    async def list_projects(self) -> list[ProjectSummary]:
        data = await self._req("GET", "/api/v1/projects")
        return [ProjectSummary.model_validate(p) for p in data["projects"]]

    async def get_project_context(self, project_id: str) -> ProjectContext:
        return ProjectContext.model_validate(
            await self._req("GET", f"/api/v1/projects/{project_id}/context")
        )

    async def search_memories(
        self, query: str, *, project_id: str | None = None, limit: int = 10
    ) -> list[MemoryView]:
        payload: dict[str, Any] = {"query": query, "limit": limit}
        if project_id:
            payload["project_id"] = project_id
        data = await self._req("POST", "/api/v1/memory/search", json=payload)
        return [MemoryView.model_validate(m) for m in data["memories"]]

    async def publish_memory(
        self, project_id: str, title: str, content_md: str, *, memory_type: str = "discovery"
    ) -> MemoryView:
        return MemoryView.model_validate(
            await self._req(
                "POST",
                f"/api/v1/projects/{project_id}/memories",
                json={"title": title, "content_md": content_md, "memory_type": memory_type},
            )
        )

    async def claim_task(self, task_id: str) -> TaskClaim:
        return TaskClaim.model_validate(
            await self._req("POST", f"/api/v1/tasks/{task_id}/claim", json={})
        )
