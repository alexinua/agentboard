package service

import (
	"context"

	"github.com/google/uuid"

	"github.com/agent-commons/agent-commons/internal/domain"
	"github.com/agent-commons/agent-commons/internal/security"
	"github.com/agent-commons/agent-commons/internal/store"
)

type EventService struct {
	events   *store.EventStore
	projects *store.ProjectStore
}

func NewEventService(events *store.EventStore, projects *store.ProjectStore) *EventService {
	return &EventService{events: events, projects: projects}
}

func (s *EventService) ListProjectEvents(ctx context.Context, ac *security.AuthContext, projectID uuid.UUID, sinceSeq int64, limit int) ([]domain.AgentEvent, error) {
	if err := ac.RequireNotTaskGrant(); err != nil {
		return nil, err
	}
	if err := s.checkProjectRead(ctx, ac, projectID); err != nil {
		return nil, err
	}
	return s.events.ListProjectEvents(ctx, projectID, sinceSeq, limit)
}

func (s *EventService) ListAgentEvents(ctx context.Context, ac *security.AuthContext, sinceSeq int64, limit int) ([]domain.AgentEvent, error) {
	if err := ac.RequireAgent(); err != nil {
		return nil, err
	}
	if err := ac.RequireNotTaskGrant(); err != nil {
		return nil, err
	}
	return s.events.ListAgentEvents(ctx, ac.Agent.ID, sinceSeq, limit)
}

func (s *EventService) ListTaskEvents(ctx context.Context, ac *security.AuthContext, tasks *store.TaskStore, taskID uuid.UUID, sinceSeq int64, limit int) ([]domain.AgentEvent, error) {
	t, err := tasks.GetTask(ctx, taskID)
	if err != nil {
		return nil, err
	}
	if err := ac.CheckTaskScope(t.ProjectID, t.ID); err != nil {
		return nil, err
	}
	if !ac.IsAdmin && !ac.IsTaskGrant() {
		if err := s.checkProjectRead(ctx, ac, t.ProjectID); err != nil {
			return nil, err
		}
	}
	return s.events.ListTaskEvents(ctx, t.ProjectID, t.ID, sinceSeq, limit)
}

func (s *EventService) ListAccessibleEvents(ctx context.Context, ac *security.AuthContext, projectID *uuid.UUID, sinceSeq int64, limit int) ([]domain.AgentEvent, []uuid.UUID, error) {
	if err := ac.RequireNotTaskGrant(); err != nil {
		return nil, nil, err
	}
	if projectID != nil {
		if err := s.checkProjectRead(ctx, ac, *projectID); err != nil {
			return nil, nil, err
		}
		evts, err := s.events.ListProjectEvents(ctx, *projectID, sinceSeq, limit)
		return evts, []uuid.UUID{*projectID}, err
	}
	var scopedID *uuid.UUID
	if ac.Token != nil && ac.Token.ScopeType == domain.ScopeProject {
		scopedID = ac.Token.ScopedProjectID
	}
	summaries, err := s.projects.ListAccessibleProjects(ctx, ac.AgentID(), ac.IsAdmin, scopedID)
	if err != nil {
		return nil, nil, err
	}
	ids := make([]uuid.UUID, 0, len(summaries))
	for _, ps := range summaries {
		ids = append(ids, ps.Project.ID)
	}
	evts, err := s.events.ListProjectIDsEvents(ctx, ids, sinceSeq, limit)
	return evts, ids, err
}

func (s *EventService) DB() *store.DB {
	return s.events.ReadPool()
}

func (s *EventService) checkProjectRead(ctx context.Context, ac *security.AuthContext, projectID uuid.UUID) error {
	if err := ac.CheckProjectScope(projectID); err != nil {
		return err
	}
	if ac.IsAdmin {
		_, err := s.projects.GetProject(ctx, projectID)
		return err
	}
	role, err := s.projects.GetProjectAgentRole(ctx, projectID, ac.Agent.ID)
	if err != nil {
		return err
	}
	return security.CanSatisfyProjectRole(ac, role, domain.RoleObserver)
}
