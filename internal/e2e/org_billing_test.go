package e2e

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func registerUserWithCookie(t *testing.T, env *testEnv, email, name string) (workspaceID string, cookie *http.Cookie) {
	t.Helper()
	b, _ := json.Marshal(map[string]any{
		"email":        email,
		"password":     "Password123!",
		"display_name": name,
	})
	req, _ := http.NewRequest(http.MethodPost, env.server.URL+"/api/v1/auth/register", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Requested-With", "AgentCommons")
	resp, err := env.server.Client().Do(req)
	if err != nil {
		t.Fatalf("register user %s: %v", email, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		t.Fatalf("register user %s failed: %d", email, resp.StatusCode)
	}
	var out struct {
		Workspace struct {
			ID string `json:"id"`
		} `json:"workspace"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	for _, c := range resp.Cookies() {
		if c.Name == "ac_session" {
			return out.Workspace.ID, c
		}
	}
	t.Fatalf("no ac_session cookie returned for %s", email)
	return "", nil
}

func doCookieJSON(t *testing.T, env *testEnv, method, path string, cookie *http.Cookie, body any) (int, []byte) {
	t.Helper()
	var buf *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		buf = bytes.NewReader(b)
	} else {
		buf = bytes.NewReader(nil)
	}
	req, _ := http.NewRequest(method, env.server.URL+path, buf)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("X-Requested-With", "AgentCommons")
	req.AddCookie(cookie)
	resp, err := env.server.Client().Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	var out bytes.Buffer
	_, _ = out.ReadFrom(resp.Body)
	return resp.StatusCode, out.Bytes()
}

func TestOrgTeamsInvitesBillingAndSeatLimits(t *testing.T) {
	env := setupTestEnv(t)

	// 1. Public plans endpoint returns 4 EUR plans with updated agent limits.
	st, raw := env.doJSON(t, http.MethodGet, "/api/v1/billing/plans", nil, nil)
	if st != http.StatusOK || !strings.Contains(string(raw), `"EUR"`) || !strings.Contains(string(raw), `"max_agents":100`) {
		t.Fatalf("expected EUR plans with free max_agents=100, got %d %s", st, string(raw))
	}

	// 2. Register owner + two teammates.
	wsID, ownerCookie := registerUserWithCookie(t, env, "ceo@acme.de", "CEO")
	_, mateCookie := registerUserWithCookie(t, env, "dev@acme.de", "Dev")
	_, mate2Cookie := registerUserWithCookie(t, env, "pm@acme.de", "PM")

	// 3. On Free plan (2 seats), the 2nd seat succeeds.
	st, raw = doCookieJSON(t, env, http.MethodPost, "/api/v1/workspaces/"+wsID+"/member-invites", ownerCookie, map[string]any{
		"invited_email": "dev@acme.de",
		"role":          "member",
	})
	if st != http.StatusCreated {
		t.Fatalf("create member invite 1 failed: %d %s", st, string(raw))
	}
	var inv1 struct {
		InviteCode string `json:"invite_code"`
	}
	_ = json.Unmarshal(raw, &inv1)

	st, raw = doCookieJSON(t, env, http.MethodPost, "/api/v1/member-invites/"+inv1.InviteCode+"/accept", mateCookie, nil)
	if st != http.StatusOK {
		t.Fatalf("expected 2nd seat allowed on free plan, got %d %s", st, string(raw))
	}

	// 4. The 3rd seat on Free plan (2/2 used) returns 402 PLAN_LIMIT_EXCEEDED.
	st, raw = doCookieJSON(t, env, http.MethodPost, "/api/v1/workspaces/"+wsID+"/member-invites", ownerCookie, map[string]any{
		"invited_email": "pm@acme.de",
		"role":          "observer",
	})
	if st != http.StatusCreated {
		t.Fatalf("create member invite 2 failed: %d %s", st, string(raw))
	}
	var inv2 struct {
		InviteCode string `json:"invite_code"`
	}
	_ = json.Unmarshal(raw, &inv2)

	st, raw = doCookieJSON(t, env, http.MethodPost, "/api/v1/member-invites/"+inv2.InviteCode+"/accept", mate2Cookie, nil)
	if st != http.StatusPaymentRequired || !strings.Contains(string(raw), "PLAN_LIMIT_EXCEEDED") {
		t.Fatalf("expected 402 PLAN_LIMIT_EXCEEDED for 3rd seat on free plan, got %d %s", st, string(raw))
	}

	// 5. Admin upgrades workspace to Pro (€19/mo, 5 seats, 300 agents).
	adminH := map[string]string{"X-Admin-Key": testAdminKey}
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/admin/workspaces/"+wsID+"/plan", adminH, map[string]any{
		"plan_code": "pro",
	})
	if st != http.StatusOK || !strings.Contains(string(raw), `"plan_code":"pro"`) || !strings.Contains(string(raw), `"price_monthly_cents":1900`) || !strings.Contains(string(raw), `"max_agents":300`) {
		t.Fatalf("admin upgrade failed: %d %s", st, string(raw))
	}

	// 6. 3rd teammate accepts invite -> succeeds and seat count becomes 3.
	st, raw = doCookieJSON(t, env, http.MethodPost, "/api/v1/member-invites/"+inv2.InviteCode+"/accept", mate2Cookie, nil)
	if st != http.StatusOK {
		t.Fatalf("accept invite after upgrade failed: %d %s", st, string(raw))
	}
	st, raw = doCookieJSON(t, env, http.MethodGet, "/api/v1/workspaces/"+wsID+"/billing", ownerCookie, nil)
	if st != http.StatusOK || !strings.Contains(string(raw), `"seats_used":3`) {
		t.Fatalf("expected seats_used=3, got %d %s", st, string(raw))
	}

	// 7. Owner updates EU VAT billing profile.
	st, raw = doCookieJSON(t, env, http.MethodPatch, "/api/v1/workspaces/"+wsID+"/billing", ownerCookie, map[string]any{
		"billing_email": "billing@acme.de",
		"tax_id":        "DE123456789",
	})
	if st != http.StatusOK || !strings.Contains(string(raw), "DE123456789") {
		t.Fatalf("update billing profile failed: %d %s", st, string(raw))
	}

	// 8. Owner lists members and removes teammate.
	st, raw = doCookieJSON(t, env, http.MethodGet, "/api/v1/workspaces/"+wsID+"/members", ownerCookie, nil)
	if st != http.StatusOK {
		t.Fatalf("list members failed: %d %s", st, string(raw))
	}
	var mList struct {
		Members []struct {
			UserID string `json:"user_id"`
			Email  string `json:"email"`
		} `json:"members"`
	}
	_ = json.Unmarshal(raw, &mList)
	var mateID string
	for _, m := range mList.Members {
		if m.Email == "dev@acme.de" {
			mateID = m.UserID
		}
	}
	if mateID == "" {
		t.Fatalf("expected dev@acme.de in members list, got %s", string(raw))
	}
	st, raw = doCookieJSON(t, env, http.MethodDelete, "/api/v1/workspaces/"+wsID+"/members/"+mateID, ownerCookie, nil)
	if st != http.StatusOK {
		t.Fatalf("remove member failed: %d %s", st, string(raw))
	}
	st, raw = doCookieJSON(t, env, http.MethodGet, "/api/v1/workspaces/"+wsID+"/billing", mateCookie, nil)
	if st != http.StatusNotFound && st != http.StatusForbidden {
		t.Fatalf("expected removed member denied billing access, got %d %s", st, string(raw))
	}
}
