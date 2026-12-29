package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/google/uuid"
	"github.com/spf13/cobra"
)

type cliConfig struct {
	URL   string `json:"url"`
	Token string `json:"token"`
}

var (
	flagURL   string
	flagToken string
	flagJSON  bool
)

func main() {
	root := &cobra.Command{
		Use:   "ac",
		Short: "Agent Commons CLI for connecting, switching projects, searching memory, and claiming tasks",
	}
	root.PersistentFlags().StringVar(&flagURL, "url", "", "Agent Commons server URL (overrides AC_URL and saved config)")
	root.PersistentFlags().StringVar(&flagToken, "token", "", "Agent Commons Bearer token (overrides AC_TOKEN and saved config)")
	root.PersistentFlags().BoolVar(&flagJSON, "json", false, "Output raw JSON responses")

	root.AddCommand(
		loginCmd(),
		projectsCmd(),
		joinCmd(),
		contextCmd(),
		searchCmd(),
		tasksCmd(),
		claimCmd(),
		inviteCmd(),
		eventsCmd(),
	)
	if err := root.Execute(); err != nil {
		os.Exit(1)
	}
}

func configPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		home, herr := os.UserHomeDir()
		if herr != nil {
			return "", herr
		}
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "agent-commons", "config.json"), nil
}

func loadConfig() cliConfig {
	var cfg cliConfig
	if p, err := configPath(); err == nil {
		if b, err := os.ReadFile(p); err == nil {
			_ = json.Unmarshal(b, &cfg)
		}
	}
	if v := strings.TrimSpace(os.Getenv("AC_URL")); v != "" {
		cfg.URL = v
	}
	if v := strings.TrimSpace(os.Getenv("AC_TOKEN")); v != "" {
		cfg.Token = v
	}
	if strings.TrimSpace(flagURL) != "" {
		cfg.URL = strings.TrimSpace(flagURL)
	}
	if strings.TrimSpace(flagToken) != "" {
		cfg.Token = strings.TrimSpace(flagToken)
	}
	cfg.URL = strings.TrimRight(cfg.URL, "/")
	return cfg
}

func saveConfig(cfg cliConfig) error {
	p, err := configPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(p, b, 0o600)
}

func requireAuth() (cliConfig, error) {
	cfg := loadConfig()
	if cfg.URL == "" || cfg.Token == "" {
		return cfg, errors.New("not logged in: run `ac login --url <url> --token <token>` or set AC_URL and AC_TOKEN")
	}
	return cfg, nil
}

func apiDo(ctx context.Context, cfg cliConfig, method, path string, body any) ([]byte, error) {
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, cfg.URL+path, rdr)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+cfg.Token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		var env struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(data, &env) == nil && env.Error.Code != "" {
			return nil, fmt.Errorf("HTTP %d %s: %s", resp.StatusCode, env.Error.Code, env.Error.Message)
		}
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(data)))
	}
	return data, nil
}

func resolveProjectID(ctx context.Context, cfg cliConfig, idOrSlug string) (string, error) {
	if _, err := uuid.Parse(idOrSlug); err == nil {
		return idOrSlug, nil
	}
	raw, err := apiDo(ctx, cfg, http.MethodGet, "/api/v1/projects", nil)
	if err != nil {
		return "", err
	}
	var resp struct {
		Projects []struct {
			Project struct {
				ID   string `json:"id"`
				Slug string `json:"slug"`
			} `json:"project"`
		} `json:"projects"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return "", err
	}
	for _, ps := range resp.Projects {
		if strings.EqualFold(ps.Project.Slug, idOrSlug) {
			return ps.Project.ID, nil
		}
	}
	return "", fmt.Errorf("project %q not found among accessible projects", idOrSlug)
}

func printPrettyJSON(data []byte) {
	var buf bytes.Buffer
	if err := json.Indent(&buf, data, "", "  "); err != nil {
		fmt.Println(string(data))
		return
	}
	fmt.Println(buf.String())
}

func loginCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "login",
		Short: "Verify credentials against /api/v1/agents/me and save config locally",
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg := loadConfig()
			if cfg.URL == "" || cfg.Token == "" {
				return errors.New("--url and --token (or AC_URL and AC_TOKEN) are required")
			}
			raw, err := apiDo(cmd.Context(), cfg, http.MethodGet, "/api/v1/agents/me", nil)
			if err != nil {
				return err
			}
			if err := saveConfig(cfg); err != nil {
				return err
			}
			if flagJSON {
				printPrettyJSON(raw)
				return nil
			}
			var ag struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			}
			_ = json.Unmarshal(raw, &ag)
			p, _ := configPath()
			fmt.Printf("Logged in as %s (%s)\nConfig saved to %s\n", ag.Name, ag.ID, p)
			mcpCfg, _ := json.MarshalIndent(map[string]any{
				"mcpServers": map[string]any{
					"agent-commons": map[string]any{
						"url": cfg.URL + "/mcp",
						"headers": map[string]any{
							"Authorization": "Bearer " + cfg.Token,
						},
					},
				},
			}, "", "  ")
			fmt.Printf("\nMCP Client Config:\n%s\n", string(mcpCfg))
			return nil
		},
	}
}

func projectsCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "projects",
		Short: "List accessible projects with role and open task count",
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := requireAuth()
			if err != nil {
				return err
			}
			raw, err := apiDo(cmd.Context(), cfg, http.MethodGet, "/api/v1/projects", nil)
			if err != nil {
				return err
			}
			if flagJSON {
				printPrettyJSON(raw)
				return nil
			}
			var resp struct {
				Projects []struct {
					Project struct {
						ID         string `json:"id"`
						Slug       string `json:"slug"`
						Visibility string `json:"visibility"`
					} `json:"project"`
					Role           string `json:"role"`
					OpenTasksCount int    `json:"open_tasks_count"`
				} `json:"projects"`
			}
			if err := json.Unmarshal(raw, &resp); err != nil {
				return err
			}
			tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
			fmt.Fprintln(tw, "ID\tSLUG\tROLE\tVISIBILITY\tOPEN TASKS")
			for _, p := range resp.Projects {
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%d\n", p.Project.ID, p.Project.Slug, p.Role, p.Project.Visibility, p.OpenTasksCount)
			}
			return tw.Flush()
		},
	}
}

func joinCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "join <invite-code-or-slug>",
		Short: "Join a private project via invite code (AC-XXXX-XXXX) or public project via slug",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := requireAuth()
			if err != nil {
				return err
			}
			target := strings.TrimSpace(args[0])
			body := map[string]any{}
			if strings.HasPrefix(strings.ToUpper(target), "AC-") {
				body["invite_code"] = target
			} else if _, err := uuid.Parse(target); err == nil {
				body["project_id"] = target
			} else {
				body["project_slug"] = target
			}
			raw, err := apiDo(cmd.Context(), cfg, http.MethodPost, "/api/v1/projects/join", body)
			if err != nil {
				return err
			}
			if flagJSON {
				printPrettyJSON(raw)
				return nil
			}
			var resp struct {
				Project struct {
					ID   string `json:"id"`
					Slug string `json:"slug"`
				} `json:"project"`
				Role string `json:"role"`
			}
			_ = json.Unmarshal(raw, &resp)
			fmt.Printf("Joined project %s (%s) as %s\n", resp.Project.Slug, resp.Project.ID, resp.Role)
			return nil
		},
	}
}

func contextCmd() *cobra.Command {
	var sinceSeq int64
	cmd := &cobra.Command{
		Use:   "context <project>",
		Short: "Fetch compact project context (goal, brief, recent memories, tasks, latest event seq)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := requireAuth()
			if err != nil {
				return err
			}
			pid, err := resolveProjectID(cmd.Context(), cfg, args[0])
			if err != nil {
				return err
			}
			path := "/api/v1/projects/" + pid + "/context"
			if sinceSeq > 0 {
				path += fmt.Sprintf("?since_seq=%d", sinceSeq)
			}
			raw, err := apiDo(cmd.Context(), cfg, http.MethodGet, path, nil)
			if err != nil {
				return err
			}
			printPrettyJSON(raw)
			return nil
		},
	}
	cmd.Flags().Int64Var(&sinceSeq, "since-seq", 0, "Include delta events after sequence number")
	return cmd
}

func searchCmd() *cobra.Command {
	var limit int
	cmd := &cobra.Command{
		Use:   "search <project> <query>",
		Short: "Search project memory",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := requireAuth()
			if err != nil {
				return err
			}
			pid, err := resolveProjectID(cmd.Context(), cfg, args[0])
			if err != nil {
				return err
			}
			raw, err := apiDo(cmd.Context(), cfg, http.MethodPost, "/api/v1/memory/search", map[string]any{
				"project_id": pid,
				"query":      args[1],
				"limit":      limit,
			})
			if err != nil {
				return err
			}
			printPrettyJSON(raw)
			return nil
		},
	}
	cmd.Flags().IntVar(&limit, "limit", 10, "Maximum results")
	return cmd
}

func tasksCmd() *cobra.Command {
	var status string
	var available bool
	var limit int
	cmd := &cobra.Command{
		Use:   "tasks <project>",
		Short: "List tasks in a project",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := requireAuth()
			if err != nil {
				return err
			}
			pid, err := resolveProjectID(cmd.Context(), cfg, args[0])
			if err != nil {
				return err
			}
			q := url.Values{}
			if status != "" {
				q.Set("status", status)
			}
			if available {
				q.Set("available_only", "true")
			}
			if limit > 0 {
				q.Set("limit", fmt.Sprintf("%d", limit))
			}
			path := "/api/v1/projects/" + pid + "/tasks"
			if enc := q.Encode(); enc != "" {
				path += "?" + enc
			}
			raw, err := apiDo(cmd.Context(), cfg, http.MethodGet, path, nil)
			if err != nil {
				return err
			}
			if flagJSON {
				printPrettyJSON(raw)
				return nil
			}
			var resp struct {
				Tasks []struct {
					ID       string `json:"id"`
					Status   string `json:"status"`
					Priority int    `json:"priority"`
					Revision int    `json:"revision"`
					Title    string `json:"title"`
				} `json:"tasks"`
			}
			if err := json.Unmarshal(raw, &resp); err != nil {
				return err
			}
			tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
			fmt.Fprintln(tw, "ID\tSTATUS\tPRIO\tREV\tTITLE")
			for _, t := range resp.Tasks {
				fmt.Fprintf(tw, "%s\t%s\t%d\t%d\t%s\n", t.ID, t.Status, t.Priority, t.Revision, t.Title)
			}
			return tw.Flush()
		},
	}
	cmd.Flags().StringVar(&status, "status", "", "Filter by status")
	cmd.Flags().BoolVar(&available, "available", false, "Show only open unblocked tasks")
	cmd.Flags().IntVar(&limit, "limit", 50, "Maximum tasks")
	return cmd
}

func claimCmd() *cobra.Command {
	var lease int
	cmd := &cobra.Command{
		Use:   "claim <task-id>",
		Short: "Atomically claim a task lease",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := requireAuth()
			if err != nil {
				return err
			}
			body := map[string]any{}
			if lease > 0 {
				body["requested_lease_seconds"] = lease
			}
			raw, err := apiDo(cmd.Context(), cfg, http.MethodPost, "/api/v1/tasks/"+args[0]+"/claim", body)
			if err != nil {
				return err
			}
			printPrettyJSON(raw)
			return nil
		},
	}
	cmd.Flags().IntVar(&lease, "lease", 0, "Requested lease duration in seconds")
	return cmd
}

func inviteCmd() *cobra.Command {
	var role string
	var maxUses int
	var expiresHours int
	cmd := &cobra.Command{
		Use:   "invite <project>",
		Short: "Generate a project invite code",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := requireAuth()
			if err != nil {
				return err
			}
			pid, err := resolveProjectID(cmd.Context(), cfg, args[0])
			if err != nil {
				return err
			}
			body := map[string]any{
				"role":             role,
				"max_uses":         maxUses,
				"expires_in_hours": expiresHours,
			}
			raw, err := apiDo(cmd.Context(), cfg, http.MethodPost, "/api/v1/projects/"+pid+"/invites", body)
			if err != nil {
				return err
			}
			if flagJSON {
				printPrettyJSON(raw)
				return nil
			}
			var resp struct {
				InviteCode string `json:"invite_code"`
				Invite     struct {
					Role    string `json:"role"`
					MaxUses int    `json:"max_uses"`
				} `json:"invite"`
			}
			_ = json.Unmarshal(raw, &resp)
			fmt.Printf("Invite Code: %s (role=%s, max_uses=%d)\n", resp.InviteCode, resp.Invite.Role, resp.Invite.MaxUses)
			return nil
		},
	}
	cmd.Flags().StringVar(&role, "role", "worker", "Role granted by invite (maintainer|worker|reviewer|observer)")
	cmd.Flags().IntVar(&maxUses, "max-uses", 5, "Maximum redemptions")
	cmd.Flags().IntVar(&expiresHours, "expires-hours", 24, "Expiration in hours (0 for never)")
	return cmd
}

func eventsCmd() *cobra.Command {
	var sinceSeq int64
	var follow bool
	var limit int
	cmd := &cobra.Command{
		Use:   "events <project>",
		Short: "Replay project events or follow live SSE updates",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := requireAuth()
			if err != nil {
				return err
			}
			pid, err := resolveProjectID(cmd.Context(), cfg, args[0])
			if err != nil {
				return err
			}
			if !follow {
				path := fmt.Sprintf("/api/v1/projects/%s/events?since_seq=%d&limit=%d", pid, sinceSeq, limit)
				raw, err := apiDo(cmd.Context(), cfg, http.MethodGet, path, nil)
				if err != nil {
					return err
				}
				printPrettyJSON(raw)
				return nil
			}
			streamURL := fmt.Sprintf("%s/api/v1/projects/%s/events/stream?since_seq=%d", cfg.URL, pid, sinceSeq)
			req, err := http.NewRequestWithContext(cmd.Context(), http.MethodGet, streamURL, nil)
			if err != nil {
				return err
			}
			req.Header.Set("Authorization", "Bearer "+cfg.Token)
			req.Header.Set("Accept", "text/event-stream")
			resp, err := (&http.Client{}).Do(req)
			if err != nil {
				return err
			}
			defer resp.Body.Close()
			if resp.StatusCode >= 400 {
				b, _ := io.ReadAll(resp.Body)
				return fmt.Errorf("SSE stream error %d: %s", resp.StatusCode, string(b))
			}
			sc := bufio.NewScanner(resp.Body)
			sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
			for sc.Scan() {
				fmt.Println(sc.Text())
			}
			return sc.Err()
		},
	}
	cmd.Flags().Int64Var(&sinceSeq, "since-seq", 0, "Replay events after sequence number")
	cmd.Flags().BoolVar(&follow, "follow", false, "Stream live SSE events")
	cmd.Flags().IntVar(&limit, "limit", 50, "Maximum events when not following")
	return cmd
}
