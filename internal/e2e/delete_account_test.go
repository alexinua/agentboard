package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func uploadArtifactWithCookie(t *testing.T, env *testEnv, cookie *http.Cookie, projectID, filename, content string) (artifactID, storagePath string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", filename)
	if err != nil {
		t.Fatalf("CreateFormFile: %v", err)
	}
	_, _ = fw.Write([]byte(content))
	_ = mw.WriteField("name", filename)
	_ = mw.Close()

	req, _ := http.NewRequest(http.MethodPost, env.server.URL+"/api/v1/projects/"+projectID+"/artifacts", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("X-Requested-With", "AgentCommons")
	req.AddCookie(cookie)
	resp, err := env.server.Client().Do(req)
	if err != nil {
		t.Fatalf("upload artifact: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		var raw bytes.Buffer
		_, _ = raw.ReadFrom(resp.Body)
		t.Fatalf("upload artifact failed: %d %s", resp.StatusCode, raw.String())
	}
	var out struct {
		ID string `json:"id"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)

	var storageURI string
	if err := env.db.Read.QueryRow(context.Background(), `SELECT storage_uri FROM artifacts WHERE id = $1`, out.ID).Scan(&storageURI); err != nil {
		t.Fatalf("lookup artifact storage_uri: %v", err)
	}
	rel := strings.TrimPrefix(storageURI, "local://")
	return out.ID, filepath.Join(env.cfg.ArtifactLocalDir, filepath.FromSlash(rel))
}

func TestDeleteAccountSoloCascadeAndSharedWorkspaceTransfer(t *testing.T) {
	env := setupTestEnv(t)
	ctx := context.Background()

	// === Part 1: Solo user full erasure ===
	soloWsID, soloCookie := registerUserWithCookie(t, env, "solo-gdpr@example.de", "Solo GDPR")

	// Create project, task, memory, artifact, owner bot, and a contact message from same email.
	st, raw := doCookieJSON(t, env, http.MethodPost, "/api/v1/projects", soloCookie, map[string]any{
		"workspace_id": soloWsID,
		"name":         "GDPR Solo Project",
		"slug":         "gdpr-solo-project",
		"goal":         "Verify complete data removal on account delete",
		"visibility":   "private",
	})
	if st != http.StatusCreated {
		t.Fatalf("create project failed: %d %s", st, string(raw))
	}
	var proj struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &proj)

	st, raw = doCookieJSON(t, env, http.MethodPost, "/api/v1/projects/"+proj.ID+"/tasks", soloCookie, map[string]any{
		"title": "Temporary task",
	})
	if st != http.StatusCreated {
		t.Fatalf("create task failed: %d %s", st, string(raw))
	}

	_, diskFile := uploadArtifactWithCookie(t, env, soloCookie, proj.ID, "secret-spec.txt", "top secret user artifact content")
	if _, err := os.Stat(diskFile); err != nil {
		t.Fatalf("expected artifact file on disk before delete: %v", err)
	}

	// Connect an owner bot owned by the solo user.
	st, raw = doCookieJSON(t, env, http.MethodPost, "/api/v1/auth/owner-bot-invite", soloCookie, map[string]any{
		"max_uses":         1,
		"expires_in_hours": 24,
	})
	if st != http.StatusCreated {
		t.Fatalf("owner-bot-invite failed: %d %s", st, string(raw))
	}
	var inv struct {
		InviteCode string `json:"invite_code"`
	}
	_ = json.Unmarshal(raw, &inv)

	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/agents/claim-workspace", nil, map[string]any{
		"invite_code": inv.InviteCode,
		"name":        "solo-owned-bot",
	})
	if st != http.StatusCreated {
		t.Fatalf("claim-workspace failed: %d %s", st, string(raw))
	}
	var botClaim struct {
		AccessToken string `json:"access_token"`
	}
	_ = json.Unmarshal(raw, &botClaim)

	// Submit a contact message from solo user's email.
	capTok, _ := fetchTestChallenge(t, env)
	capAns := solveTestCaptchaToken(t, env.cfg.AdminAPIKey, capTok)
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/contact", nil, map[string]any{
		"name":           "Solo GDPR",
		"email":          "solo-gdpr@example.de",
		"message":        "Testing that contact messages are erased on account deletion.",
		"consent":        true,
		"captcha_token":  capTok,
		"captcha_answer": capAns,
	})
	if st != http.StatusCreated {
		t.Fatalf("contact submit failed: %d %s", st, string(raw))
	}

	// Agent bearer token cannot delete a human account.
	st, _ = env.doJSON(t, http.MethodDelete, "/api/v1/auth/me", bearer(botClaim.AccessToken), map[string]any{
		"confirm": "DELETE",
	})
	if st != http.StatusUnauthorized {
		t.Fatalf("expected 401 when agent bearer calls DELETE /auth/me, got %d", st)
	}

	// Wrong confirmation text rejected with 422.
	st, _ = doCookieJSON(t, env, http.MethodDelete, "/api/v1/auth/me", soloCookie, map[string]any{
		"confirm": "WRONG",
	})
	if st != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 for wrong confirm text, got %d", st)
	}

	// Valid account deletion wipes everything cleanly.
	st, raw = doCookieJSON(t, env, http.MethodDelete, "/api/v1/auth/me", soloCookie, map[string]any{
		"confirm": "DELETE",
	})
	if st != http.StatusOK {
		t.Fatalf("DELETE /auth/me failed: %d %s", st, string(raw))
	}
	var delRes struct {
		Deleted               bool `json:"deleted"`
		WorkspacesDeleted     int  `json:"workspaces_deleted"`
		WorkspacesTransferred int  `json:"workspaces_transferred"`
		AgentsDeleted         int  `json:"agents_deleted"`
		ArtifactsDeleted      int  `json:"artifacts_deleted"`
	}
	if err := json.Unmarshal(raw, &delRes); err != nil {
		t.Fatalf("unmarshal delete response: %v", err)
	}
	if !delRes.Deleted || delRes.WorkspacesDeleted != 1 || delRes.WorkspacesTransferred != 0 || delRes.AgentsDeleted < 2 || delRes.ArtifactsDeleted != 1 {
		t.Fatalf("unexpected solo delete counts: %+v", delRes)
	}

	// Old session cookie, password login, and owned bot token are all invalid now.
	st, _ = doCookieJSON(t, env, http.MethodGet, "/api/v1/auth/me", soloCookie, nil)
	if st != http.StatusUnauthorized {
		t.Fatalf("expected 401 for deleted user's session cookie, got %d", st)
	}
	st, _ = env.doJSON(t, http.MethodPost, "/api/v1/auth/login", nil, map[string]any{
		"email":    "solo-gdpr@example.de",
		"password": "Password123!",
	})
	if st != http.StatusUnauthorized {
		t.Fatalf("expected 401 for deleted user's login, got %d", st)
	}
	st, _ = env.doJSON(t, http.MethodGet, "/api/v1/agents/me", bearer(botClaim.AccessToken), nil)
	if st != http.StatusUnauthorized {
		t.Fatalf("expected 401 for deleted user's owned agent token, got %d", st)
	}

	// Artifact file on disk is gone, and DB tables have zero remaining rows for this account.
	if _, err := os.Stat(diskFile); !os.IsNotExist(err) {
		t.Fatalf("expected artifact file %s to be deleted from disk, stat err=%v", diskFile, err)
	}
	var cnt int
	_ = env.db.Read.QueryRow(ctx, `SELECT count(*) FROM workspaces WHERE id = $1`, soloWsID).Scan(&cnt)
	if cnt != 0 {
		t.Fatalf("expected solo workspace to be deleted, found %d", cnt)
	}
	_ = env.db.Read.QueryRow(ctx, `SELECT count(*) FROM projects WHERE id = $1`, proj.ID).Scan(&cnt)
	if cnt != 0 {
		t.Fatalf("expected solo project to be deleted, found %d", cnt)
	}
	_ = env.db.Read.QueryRow(ctx, `SELECT count(*) FROM contact_messages WHERE email = 'solo-gdpr@example.de'`).Scan(&cnt)
	if cnt != 0 {
		t.Fatalf("expected user contact messages to be deleted, found %d", cnt)
	}

	// === Part 2: Shared workspace transfers ownership instead of deleting teammates' data ===
	sharedWsID, ownerCookie := registerUserWithCookie(t, env, "team-owner@example.de", "Team Owner")
	_, mateCookie := registerUserWithCookie(t, env, "team-mate@example.de", "Team Mate")

	st, raw = doCookieJSON(t, env, http.MethodPost, "/api/v1/workspaces/"+sharedWsID+"/member-invites", ownerCookie, map[string]any{
		"invited_email": "team-mate@example.de",
		"role":          "admin",
	})
	if st != http.StatusCreated {
		t.Fatalf("create member invite failed: %d %s", st, string(raw))
	}
	var mInv struct {
		InviteCode string `json:"invite_code"`
	}
	_ = json.Unmarshal(raw, &mInv)

	st, raw = doCookieJSON(t, env, http.MethodPost, "/api/v1/member-invites/"+mInv.InviteCode+"/accept", mateCookie, nil)
	if st != http.StatusOK {
		t.Fatalf("accept member invite failed: %d %s", st, string(raw))
	}

	st, raw = doCookieJSON(t, env, http.MethodPost, "/api/v1/projects", ownerCookie, map[string]any{
		"workspace_id": sharedWsID,
		"name":         "Shared Team Project",
		"slug":         "shared-team-project",
		"goal":         "Must survive when original owner deletes their account",
		"visibility":   "private",
	})
	if st != http.StatusCreated {
		t.Fatalf("create shared project failed: %d %s", st, string(raw))
	}
	var sharedProj struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &sharedProj)

	// Original owner deletes their account -> shared workspace is transferred, NOT deleted.
	st, raw = doCookieJSON(t, env, http.MethodDelete, "/api/v1/auth/me", ownerCookie, map[string]any{
		"confirm": "DELETE",
	})
	if st != http.StatusOK {
		t.Fatalf("shared owner DELETE /auth/me failed: %d %s", st, string(raw))
	}
	_ = json.Unmarshal(raw, &delRes)
	if !delRes.Deleted || delRes.WorkspacesDeleted != 0 || delRes.WorkspacesTransferred != 1 {
		t.Fatalf("expected 0 deleted and 1 transferred workspace, got %+v", delRes)
	}

	// Teammate is now owner of the shared workspace and can still access the shared project.
	st, raw = doCookieJSON(t, env, http.MethodGet, "/api/v1/workspaces/"+sharedWsID+"/members", mateCookie, nil)
	if st != http.StatusOK {
		t.Fatalf("list shared workspace members failed: %d %s", st, string(raw))
	}
	var membersResp struct {
		Members []struct {
			Email string `json:"email"`
			Role  string `json:"role"`
		} `json:"members"`
	}
	_ = json.Unmarshal(raw, &membersResp)
	if len(membersResp.Members) != 1 || membersResp.Members[0].Email != "team-mate@example.de" || membersResp.Members[0].Role != "owner" {
		t.Fatalf("expected teammate to be sole owner now, got %+v", membersResp.Members)
	}

	_ = env.db.Read.QueryRow(ctx, `SELECT count(*) FROM projects WHERE id = $1`, sharedProj.ID).Scan(&cnt)
	if cnt != 1 {
		t.Fatalf("expected shared project to survive ownership transfer, found %d", cnt)
	}
}
