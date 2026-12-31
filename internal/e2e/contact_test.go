package e2e

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestContactFormAndAdminInbox(t *testing.T) {
	env := setupTestEnv(t)

	// 1. Missing consent is rejected.
	st, _ := env.doJSON(t, http.MethodPost, "/api/v1/contact", nil, map[string]any{
		"name":    "Alice",
		"email":   "alice@example.com",
		"subject": "Hello",
		"message": "This is a test message with enough length.",
		"consent": false,
	})
	if st != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 without consent, got %d", st)
	}

	// 2. Invalid email is rejected.
	st, _ = env.doJSON(t, http.MethodPost, "/api/v1/contact", nil, map[string]any{
		"name":    "Alice",
		"email":   "not-an-email",
		"message": "This is a test message with enough length.",
		"consent": true,
	})
	if st != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 for invalid email, got %d", st)
	}

	// 3. Honeypot filled -> 201 fake success, NOT stored.
	st, _ = env.doJSON(t, http.MethodPost, "/api/v1/contact", nil, map[string]any{
		"name":    "Spam Bot",
		"email":   "bot@spam.example",
		"message": "Buy cheap links right now at spam.example",
		"website": "https://spam.example",
		"consent": true,
	})
	if st != http.StatusCreated {
		t.Fatalf("expected 201 for honeypot sinkhole, got %d", st)
	}

	// 4. Valid submission -> 201 + ID returned.
	st, raw := env.doJSON(t, http.MethodPost, "/api/v1/contact", nil, map[string]any{
		"name":    "Max Mustermann",
		"email":   "Max@Example.de",
		"subject": "GDPR Question",
		"message": "Hello, I have a question about my workspace data.",
		"consent": true,
	})
	if st != http.StatusCreated {
		t.Fatalf("expected 201 for valid contact submission, got %d: %s", st, string(raw))
	}
	var submitResp struct {
		Received bool   `json:"received"`
		ID       string `json:"id"`
	}
	if err := json.Unmarshal(raw, &submitResp); err != nil || !submitResp.Received || submitResp.ID == "" {
		t.Fatalf("unexpected submit response: %s", string(raw))
	}

	// 5. Unauthenticated & non-admin calls to admin inbox are rejected.
	st, _ = env.doJSON(t, http.MethodGet, "/api/v1/admin/contact-messages", nil, nil)
	if st != http.StatusUnauthorized {
		t.Fatalf("expected 401 unauthenticated admin list, got %d", st)
	}
	_, workerTok, _ := createClaimedAgent(t, env, "user-contact@example.com", "regular-agent")
	st, _ = env.doJSON(t, http.MethodGet, "/api/v1/admin/contact-messages", bearer(workerTok), nil)
	if st != http.StatusForbidden {
		t.Fatalf("expected 403 non-admin list, got %d", st)
	}

	// 6. Admin lists messages -> sees exactly 1 (honeypot spam excluded).
	adminHdr := map[string]string{"X-Admin-Key": env.cfg.AdminAPIKey}
	st, raw = env.doJSON(t, http.MethodGet, "/api/v1/admin/contact-messages", adminHdr, nil)
	if st != http.StatusOK {
		t.Fatalf("admin list failed: %d %s", st, string(raw))
	}
	var listResp struct {
		Messages []struct {
			ID      string `json:"id"`
			Name    string `json:"name"`
			Email   string `json:"email"`
			Subject string `json:"subject"`
			Status  string `json:"status"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(raw, &listResp); err != nil {
		t.Fatalf("unmarshal list: %v", err)
	}
	if len(listResp.Messages) != 1 {
		t.Fatalf("expected 1 stored message (honeypot excluded), got %d", len(listResp.Messages))
	}
	if listResp.Messages[0].ID != submitResp.ID || listResp.Messages[0].Email != "max@example.de" || listResp.Messages[0].Status != "new" {
		t.Fatalf("unexpected stored message: %+v", listResp.Messages[0])
	}

	// 7. Admin updates status to replied.
	st, raw = env.doJSON(t, http.MethodPatch, "/api/v1/admin/contact-messages/"+submitResp.ID, adminHdr, map[string]any{
		"status": "replied",
	})
	if st != http.StatusOK {
		t.Fatalf("admin update status failed: %d %s", st, string(raw))
	}

	// 8. Admin deletes message (GDPR erasure).
	st, raw = env.doJSON(t, http.MethodDelete, "/api/v1/admin/contact-messages/"+submitResp.ID, adminHdr, nil)
	if st != http.StatusOK {
		t.Fatalf("admin delete failed: %d %s", st, string(raw))
	}
	st, raw = env.doJSON(t, http.MethodGet, "/api/v1/admin/contact-messages", adminHdr, nil)
	if st != http.StatusOK {
		t.Fatalf("admin list after delete failed: %d %s", st, string(raw))
	}
	_ = json.Unmarshal(raw, &listResp)
	if len(listResp.Messages) != 0 {
		t.Fatalf("expected 0 messages after delete, got %d", len(listResp.Messages))
	}
}
