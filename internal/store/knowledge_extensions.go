package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/agent-commons/agent-commons/internal/domain"
)

// SoftDeleteMemory moves a memory to the 14-day recoverable trash.
func (s *KnowledgeStore) SoftDeleteMemory(ctx context.Context, projectID, memoryID uuid.UUID) (time.Time, error) {
	var deletedAt time.Time
	err := s.db.Write.QueryRow(ctx, `
		UPDATE memories
		SET deleted_at = COALESCE(deleted_at, now()), updated_at = now()
		WHERE id = $1 AND project_id = $2
		RETURNING deleted_at
	`, memoryID, projectID).Scan(&deletedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return time.Time{}, domain.ErrNotFound("MEMORY_NOT_FOUND", "memory not found")
		}
		return time.Time{}, fmt.Errorf("soft delete memory: %w", err)
	}
	return deletedAt, nil
}

// RestoreMemory restores a soft-deleted memory from the trash back into active search.
func (s *KnowledgeStore) RestoreMemory(ctx context.Context, projectID, memoryID uuid.UUID) error {
	tag, err := s.db.Write.Exec(ctx, `
		UPDATE memories
		SET deleted_at = NULL, updated_at = now()
		WHERE id = $1 AND project_id = $2 AND deleted_at IS NOT NULL
	`, memoryID, projectID)
	if err != nil {
		return fmt.Errorf("restore memory: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrNotFound("MEMORY_NOT_FOUND", "trashed memory not found")
	}
	return nil
}

// HardDeleteMemory permanently removes a memory from PostgreSQL.
func (s *KnowledgeStore) HardDeleteMemory(ctx context.Context, projectID, memoryID uuid.UUID) error {
	tag, err := s.db.Write.Exec(ctx, `
		DELETE FROM memories WHERE id = $1 AND project_id = $2
	`, memoryID, projectID)
	if err != nil {
		return fmt.Errorf("hard delete memory: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrNotFound("MEMORY_NOT_FOUND", "memory not found")
	}
	return nil
}

// PurgeExpiredDeletedMemories permanently removes trashed memories older than retentionDays.
func (s *KnowledgeStore) PurgeExpiredDeletedMemories(ctx context.Context, retentionDays int) (int64, error) {
	if retentionDays <= 0 {
		retentionDays = 14
	}
	tag, err := s.db.Write.Exec(ctx, `
		DELETE FROM memories
		WHERE deleted_at IS NOT NULL
		  AND deleted_at < now() - make_interval(days => $1)
	`, retentionDays)
	if err != nil {
		return 0, fmt.Errorf("purge expired deleted memories: %w", err)
	}
	return tag.RowsAffected(), nil
}

// SetMemoryOutcome updates decision outcome tracking (pending | confirmed | reversed | mixed).
func (s *KnowledgeStore) SetMemoryOutcome(ctx context.Context, projectID, memoryID uuid.UUID, outcome string) error {
	tag, err := s.db.Write.Exec(ctx, `
		UPDATE memories
		SET outcome_status = $3, updated_at = now()
		WHERE id = $1 AND project_id = $2 AND deleted_at IS NULL
	`, memoryID, projectID, outcome)
	if err != nil {
		return fmt.Errorf("set memory outcome: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrNotFound("MEMORY_NOT_FOUND", "memory not found")
	}
	return nil
}

var capsuleSlotOrder = []string{
	"current-state",
	"architecture",
	"constraints",
	"decisions",
	"open-questions",
}

func classifyCapsuleSlot(memoryType string, tags []string) string {
	for _, t := range tags {
		lower := strings.ToLower(strings.TrimSpace(t))
		if strings.HasPrefix(lower, "capsule-slot:") {
			slot := strings.TrimPrefix(lower, "capsule-slot:")
			for _, allowed := range capsuleSlotOrder {
				if slot == allowed {
					return allowed
				}
			}
		}
		switch lower {
		case "current-state", "architecture", "constraints", "open-questions":
			return lower
		}
	}
	switch memoryType {
	case domain.MemoryTypeDecision:
		return "decisions"
	case domain.MemoryTypeWarning:
		return "constraints"
	case domain.MemoryTypeProcedure:
		return "architecture"
	case domain.MemoryTypeHypothesis:
		return "open-questions"
	default:
		return "current-state"
	}
}

// BuildPromptCapsule assembles a deterministic, cache-friendly, budget-capped project context
// snapshot with a strong SHA-256 ETag computed over the exact serialized text.
func (s *KnowledgeStore) BuildPromptCapsule(ctx context.Context, proj domain.Project, budgetChars int) (domain.PromptCapsule, error) {
	if budgetChars <= 0 || budgetChars > 48000 {
		budgetChars = 12000
	}

	rows, err := s.db.Read.Query(ctx, `
		SELECT id, title, content_md, memory_type, verification_status, tags
		FROM memories
		WHERE project_id = $1
		  AND deleted_at IS NULL
		  AND verification_status <> 'superseded'
		  AND (valid_until IS NULL OR valid_until > now())
		ORDER BY
			CASE verification_status WHEN 'verified' THEN 0 WHEN 'under_review' THEN 1 ELSE 2 END ASC,
			CASE memory_type WHEN 'decision' THEN 0 WHEN 'warning' THEN 1 WHEN 'procedure' THEN 2 WHEN 'fact' THEN 3 ELSE 4 END ASC,
			created_at DESC,
			id ASC
		LIMIT 120
	`, proj.ID)
	if err != nil {
		return domain.PromptCapsule{}, fmt.Errorf("query capsule memories: %w", err)
	}
	defer rows.Close()

	type cand struct {
		id         uuid.UUID
		title      string
		contentMD  string
		memoryType string
		status     string
		tags       []string
	}
	grouped := make(map[string][]cand, len(capsuleSlotOrder))
	for rows.Next() {
		var c cand
		if err := rows.Scan(&c.id, &c.title, &c.contentMD, &c.memoryType, &c.status, &c.tags); err != nil {
			return domain.PromptCapsule{}, err
		}
		slot := classifyCapsuleSlot(c.memoryType, c.tags)
		grouped[slot] = append(grouped[slot], c)
	}
	if err := rows.Err(); err != nil {
		return domain.PromptCapsule{}, err
	}

	var b strings.Builder
	// No timestamps or volatile IDs inside Text so prompt caching hits across sessions.
	fmt.Fprintf(&b, "# Project Capsule: %s (%s)\n", proj.Name, proj.Slug)
	if strings.TrimSpace(proj.Goal) != "" {
		fmt.Fprintf(&b, "Goal: %s\n", strings.TrimSpace(proj.Goal))
	}

	slots := make([]domain.PromptCapsuleSlot, 0, len(capsuleSlotOrder))
	truncated := false
	used := b.Len()

	for _, slotName := range capsuleSlotOrder {
		items := grouped[slotName]
		meta := domain.PromptCapsuleSlot{
			Slot:  slotName,
			Count: len(items),
		}
		if len(items) == 0 {
			slots = append(slots, meta)
			continue
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "\n## %s\n", strings.ReplaceAll(strings.ToUpper(slotName[:1])+slotName[1:], "-", " "))
		for _, item := range items {
			entry := fmt.Sprintf("- **%s** [%s]: %s\n", strings.TrimSpace(item.title), item.status, strings.TrimSpace(item.contentMD))
			if len(entry) > 1600 {
				entry = entry[:1597] + "...\n"
			}
			sb.WriteString(entry)
		}
		sectionText := sb.String()
		if used+len(sectionText) > budgetChars {
			meta.Omitted = true
			truncated = true
			slots = append(slots, meta)
			continue
		}
		b.WriteString(sectionText)
		used += len(sectionText)
		meta.Included = true
		idCopy := items[0].id
		meta.MemoryID = &idCopy
		meta.Title = items[0].title
		slots = append(slots, meta)
	}

	text := b.String()
	sum := sha256.Sum256([]byte(text))
	etag := `"` + hex.EncodeToString(sum[:16]) + `"`

	return domain.PromptCapsule{
		ProjectID:   proj.ID,
		ProjectName: proj.Name,
		ProjectSlug: proj.Slug,
		ETag:        etag,
		BudgetChars: budgetChars,
		UsedChars:   len(text),
		Truncated:   truncated,
		Text:        text,
		Slots:       slots,
	}, nil
}
