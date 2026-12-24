package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/yjinheon/lazyflow/internal/debugutil"
	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

// Airflow 3 API v2 endpoints
const (
	EndpointDAGs              = "/api/v2/dags"
	EndpointDAGRuns           = "/api/v2/dags/%s/dagRuns"
	EndpointAllDAGRuns        = "/api/v2/dags/~/dagRuns"
	EndpointTaskInstances     = "/api/v2/dags/%s/dagRuns/%s/taskInstances"
	EndpointTaskInstanceBatch = "/api/v2/dags/~/dagRuns/~/taskInstances/list"
	EndpointTasks             = "/api/v2/dags/%s/tasks"
	EndpointTaskLogs          = "/api/v2/dags/%s/dagRuns/%s/taskInstances/%s/logs/%d"
	EndpointHealth            = "/api/v2/monitor/health"
	EndpointDAGSource         = "/api/v2/dagSources/%s"
	EndpointConfig            = "/api/v2/config"
	EndpointConnections       = "/api/v2/connections"
	EndpointVariables         = "/api/v2/variables"
	EndpointAuthToken         = "/auth/token"
	EndpointBackfills         = "/api/v2/backfills"
	EndpointPools             = "/api/v2/pools"
)

type Client struct {
	baseURL     string
	httpClient  *http.Client
	username    string
	password    string
	rateLimiter <-chan time.Time

	// JWT token management.
	// mu protects accessToken/tokenExpiry only; it is held for nanoseconds.
	// refreshMu serializes concurrent refresh HTTP calls (avoid thundering
	// herd) but is *not* held while reading the token, so unrelated API
	// calls do not block on each other while one goroutine refreshes.
	mu          sync.Mutex
	refreshMu   sync.Mutex
	accessToken string
	tokenExpiry time.Time
}

type ClientConfig struct {
	BaseURL  string
	Username string
	Password string
	Token    string // pre-existing token (optional)
	AuthType string // ignored in Airflow 3 (always JWT)
	Timeout  time.Duration
}

func NewClient(cfg ClientConfig) *Client {
	timeout := cfg.Timeout
	if timeout == 0 {
		timeout = 30 * time.Second
	}

	c := &Client{
		baseURL:  cfg.BaseURL,
		username: cfg.Username,
		password: cfg.Password,
		httpClient: &http.Client{
			Timeout: timeout,
		},
		rateLimiter: time.Tick(100 * time.Millisecond), //nolint:staticcheck
	}

	// If a static token was provided, use it
	if cfg.Token != "" {
		c.accessToken = cfg.Token
		c.tokenExpiry = time.Now().Add(24 * time.Hour)
	}

	return c
}

// ListOptions controls pagination, ordering, and filtering for list endpoints.
type ListOptions struct {
	Limit   int
	Offset  int
	OrderBy string
	// State filters dag runs by a single state (e.g. "running"). Empty = no filter.
	State string
	// RunAfterGte filters dag runs to run_after >= this instant. Zero = no filter.
	// Prefer it over logical_date, which is null for asset-triggered runs.
	RunAfterGte time.Time
	// StartDateGte keeps only what started at or after this instant, which also
	// leaves out anything not started yet. Zero = no filter.
	StartDateGte time.Time
	// UpdatedAtGte filters dag runs to those changed since this instant. Zero = no filter.
	UpdatedAtGte time.Time
}

func (o *ListOptions) apply(q url.Values) {
	if o == nil {
		return
	}
	if o.Limit > 0 {
		q.Set("limit", fmt.Sprintf("%d", o.Limit))
	}
	if o.Offset > 0 {
		q.Set("offset", fmt.Sprintf("%d", o.Offset))
	}
	if o.OrderBy != "" {
		q.Set("order_by", o.OrderBy)
	}
	if o.State != "" {
		q.Set("state", o.State)
	}
	if !o.RunAfterGte.IsZero() {
		q.Set("run_after_gte", o.RunAfterGte.UTC().Format(time.RFC3339))
	}
	if !o.StartDateGte.IsZero() {
		q.Set("start_date_gte", o.StartDateGte.UTC().Format(time.RFC3339))
	}
	if !o.UpdatedAtGte.IsZero() {
		q.Set("updated_at_gte", o.UpdatedAtGte.UTC().Format(time.RFC3339))
	}
}

// ---------- JWT Authentication ----------

type tokenResponse struct {
	AccessToken string `json:"access_token"`
}

// tokenIsFresh reports whether the cached token is still valid (with 60s buffer).
func (c *Client) tokenIsFresh() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.accessToken != "" && time.Now().Add(60*time.Second).Before(c.tokenExpiry)
}

// ensureToken acquires or refreshes a JWT token if needed.
//
// IMPORTANT: HTTP calls are made *outside* c.mu so they do not serialize
// other goroutines reading the token via setAuth(). c.refreshMu serializes
// concurrent refreshes so we don't issue duplicate /auth/token requests.
func (c *Client) ensureToken() error {
	if c.tokenIsFresh() {
		return nil
	}

	debugutil.Tag("FZ-api", "ensureToken acquiring refreshMu")
	c.refreshMu.Lock()
	defer func() {
		c.refreshMu.Unlock()
		debugutil.Tag("FZ-api", "ensureToken released refreshMu")
	}()

	// Re-check: another goroutine may have refreshed while we waited.
	if c.tokenIsFresh() {
		return nil
	}

	if c.username == "" {
		return fmt.Errorf("no credentials configured")
	}

	body, _ := json.Marshal(map[string]string{
		"username": c.username,
		"password": c.password,
	})

	req, err := http.NewRequest("POST", c.baseURL+EndpointAuthToken, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	debugutil.Tag("FZ-api", "ensureToken POST %s START", EndpointAuthToken)
	tStart := time.Now()
	resp, err := c.httpClient.Do(req)
	debugutil.Tag("FZ-api", "ensureToken POST %s END elapsed=%v err=%v",
		EndpointAuthToken, time.Since(tStart), err)
	if err != nil {
		return fmt.Errorf("token request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		respBody, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("token request failed %s: %s", resp.Status, string(respBody))
	}

	var tok tokenResponse
	if err := json.NewDecoder(resp.Body).Decode(&tok); err != nil {
		return fmt.Errorf("decode token: %w", err)
	}

	// Store new token under c.mu (held for nanoseconds).
	c.mu.Lock()
	c.accessToken = tok.AccessToken
	// Airflow 3 default token lifetime is 24h; use 23h to be safe
	c.tokenExpiry = time.Now().Add(23 * time.Hour)
	c.mu.Unlock()
	return nil
}

// ---------- DAGs ----------

func (c *Client) GetDAGs(ctx context.Context, opts *ListOptions) (*models.DAGCollection, error) {
	var out models.DAGCollection
	if err := c.get(ctx, EndpointDAGs, opts, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ---------- DAG Runs ----------

func (c *Client) GetDAGRuns(ctx context.Context, dagId string, opts *ListOptions) (*models.DAGRunCollection, error) {
	var out models.DAGRunCollection
	endpoint := fmt.Sprintf(EndpointDAGRuns, dagId)
	if err := c.get(ctx, endpoint, opts, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetAllDAGRuns lists dag runs across all DAGs via the "~" wildcard endpoint.
// Used to compute cluster-wide latest-run-state rollups without per-DAG calls.
func (c *Client) GetAllDAGRuns(ctx context.Context, opts *ListOptions) (*models.DAGRunCollection, error) {
	var out models.DAGRunCollection
	if err := c.get(ctx, EndpointAllDAGRuns, opts, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ---------- Tasks (DAG structure) ----------

func (c *Client) GetTasks(ctx context.Context, dagId string) (*models.TaskCollection, error) {
	var out models.TaskCollection
	endpoint := fmt.Sprintf(EndpointTasks, dagId)
	if err := c.get(ctx, endpoint, nil, &out); err != nil {
		return nil, err
	}
	models.LinkUpstream(out.Tasks)
	return &out, nil
}

// ---------- Task Instances ----------

func (c *Client) GetTaskInstances(ctx context.Context, dagId, runId string, opts *ListOptions) (*models.TaskInstanceCollection, error) {
	var out models.TaskInstanceCollection
	endpoint := fmt.Sprintf(EndpointTaskInstances, dagId, runId)
	if err := c.get(ctx, endpoint, opts, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListRunTaskInstances reads one page of the task instances of several runs of a
// DAG, newest first.
func (c *Client) ListRunTaskInstances(ctx context.Context, dagId string, runIds []string, offset int) (*models.TaskInstanceCollection, error) {
	body := map[string]any{
		"dag_ids": []string{dagId}, "dag_run_ids": runIds,
		"page_offset": offset, "page_limit": PageSize,
		"order_by": "-id", // time-ordered UUIDs
	}
	var out models.TaskInstanceCollection
	if err := c.post(ctx, EndpointTaskInstanceBatch, body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ---------- Task Logs ----------

// GetTaskLogs fetches one try's log. mapIndex is -1 for unmapped tasks, and
// tryNumber defaults to 1 if <= 0.
func (c *Client) GetTaskLogs(ctx context.Context, dagId, runId, taskId string, mapIndex, tryNumber int) (string, error) {
	debugutil.Tag("FZ-api", "GET TaskLogs waitRateLimiter")
	tWait := time.Now()
	<-c.rateLimiter
	debugutil.Tag("FZ-api", "GET TaskLogs rateLimiterAcquired waited=%v", time.Since(tWait))

	if err := c.ensureToken(); err != nil {
		return "", err
	}

	if tryNumber <= 0 {
		tryNumber = 1
	}

	endpoint := fmt.Sprintf(EndpointTaskLogs, dagId, runId, taskId, tryNumber)
	reqURL := fmt.Sprintf("%s%s?map_index=%d", c.baseURL, endpoint, mapIndex)

	req, err := http.NewRequestWithContext(ctx, "GET", reqURL, nil)
	if err != nil {
		return "", fmt.Errorf("create request: %w", err)
	}
	c.setAuth(req)
	req.Header.Set("Accept", "application/json")

	debugutil.Tag("FZ-api", "GET %s START", endpoint)
	tStart := time.Now()
	resp, err := c.httpClient.Do(req)
	if err != nil {
		debugutil.Tag("FZ-api", "GET %s END elapsed=%v err=%v", endpoint, time.Since(tStart), err)
		return "", fmt.Errorf("execute request: %w", err)
	}
	defer resp.Body.Close()
	debugutil.Tag("FZ-api", "GET %s END elapsed=%v status=%d", endpoint, time.Since(tStart), resp.StatusCode)

	if resp.StatusCode != http.StatusOK {
		return "", c.readError(resp)
	}

	// Airflow 3 returns JSON:
	// {"content":[{"event":"...","timestamp":"...","level":"info","logger":"task"}, ...]}
	var logResp struct {
		Content []struct {
			Event     string `json:"event"`
			Timestamp string `json:"timestamp"`
			Level     string `json:"level"`
			Logger    string `json:"logger"`
		} `json:"content"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&logResp); err != nil {
		return "", fmt.Errorf("decode log response: %w", err)
	}

	var result strings.Builder
	for _, entry := range logResp.Content {
		result.WriteString(formatLogLine(entry.Timestamp, entry.Logger, entry.Level, entry.Event))
	}
	return result.String(), nil
}

// formatLogLine renders one structured log entry as the classic Airflow line
// "[ts] {logger} LEVEL - message", omitting whichever fields the entry lacks.
func formatLogLine(timestamp, logger, level, event string) string {
	var b strings.Builder
	if timestamp != "" {
		b.WriteString("[" + timestamp + "] ")
	}
	if logger != "" {
		b.WriteString("{" + logger + "} ")
	}
	if level != "" {
		b.WriteString(strings.ToUpper(level) + " - ")
	}
	b.WriteString(event)
	b.WriteByte('\n')
	return b.String()
}

// ---------- Health ----------

func (c *Client) GetHealth(ctx context.Context) (*models.HealthInfo, error) {
	var out models.HealthInfo
	if err := c.get(ctx, EndpointHealth, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ---------- DAG Source ----------

func (c *Client) GetDAGSource(ctx context.Context, dagId string) (string, error) {
	debugutil.Tag("FZ-api", "GET DAGSource waitRateLimiter")
	tWait := time.Now()
	<-c.rateLimiter
	debugutil.Tag("FZ-api", "GET DAGSource rateLimiterAcquired waited=%v", time.Since(tWait))

	if err := c.ensureToken(); err != nil {
		return "", err
	}

	endpoint := fmt.Sprintf(EndpointDAGSource, dagId)
	reqURL := c.baseURL + endpoint

	req, err := http.NewRequestWithContext(ctx, "GET", reqURL, nil)
	if err != nil {
		return "", fmt.Errorf("create request: %w", err)
	}
	c.setAuth(req)
	req.Header.Set("Accept", "text/plain")

	debugutil.Tag("FZ-api", "GET %s START", endpoint)
	tStart := time.Now()
	resp, err := c.httpClient.Do(req)
	if err != nil {
		debugutil.Tag("FZ-api", "GET %s END elapsed=%v err=%v", endpoint, time.Since(tStart), err)
		return "", fmt.Errorf("execute request: %w", err)
	}
	defer resp.Body.Close()
	debugutil.Tag("FZ-api", "GET %s END elapsed=%v status=%d", endpoint, time.Since(tStart), resp.StatusCode)

	if resp.StatusCode != http.StatusOK {
		return "", c.readError(resp)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("read body: %w", err)
	}
	return string(body), nil
}

// ---------- Config ----------

func (c *Client) GetConfig(ctx context.Context) (*models.AirflowConfigResponse, error) {
	var out models.AirflowConfigResponse
	if err := c.get(ctx, EndpointConfig, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ---------- Connections ----------

func (c *Client) GetConnections(ctx context.Context, opts *ListOptions) (*models.ConnectionCollection, error) {
	var out models.ConnectionCollection
	if err := c.get(ctx, EndpointConnections, opts, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ---------- Variables ----------

func (c *Client) GetVariables(ctx context.Context, opts *ListOptions) (*models.VariableCollection, error) {
	var out models.VariableCollection
	if err := c.get(ctx, EndpointVariables, opts, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ---------- DAG Operations ----------

func (c *Client) TriggerDAGRun(ctx context.Context, dagId string, body map[string]any) (*models.DAGRun, error) {
	var out models.DAGRun
	endpoint := fmt.Sprintf(EndpointDAGRuns, dagId)
	if err := c.post(ctx, endpoint, body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) PauseDAG(ctx context.Context, dagId string) error {
	return c.patch(ctx, fmt.Sprintf(EndpointDAGs+"/%s", dagId), map[string]any{"is_paused": true}, nil)
}

func (c *Client) UnpauseDAG(ctx context.Context, dagId string) error {
	return c.patch(ctx, fmt.Sprintf(EndpointDAGs+"/%s", dagId), map[string]any{"is_paused": false}, nil)
}

func (c *Client) CreateBackfill(ctx context.Context, body map[string]any) (*models.BackfillResponse, error) {
	var out models.BackfillResponse
	if err := c.post(ctx, EndpointBackfills, body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ---------- internal helpers ----------

func (c *Client) post(ctx context.Context, endpoint string, body any, out any) error {
	return c.send(ctx, http.MethodPost, endpoint, body, out)
}

func (c *Client) patch(ctx context.Context, endpoint string, body any, out any) error {
	return c.send(ctx, http.MethodPatch, endpoint, body, out)
}

func (c *Client) put(ctx context.Context, endpoint string, body any, out any) error {
	return c.send(ctx, http.MethodPut, endpoint, body, out)
}

// send issues a write request. A nil body sends no payload; a nil out discards
// the response.
func (c *Client) send(ctx context.Context, method, endpoint string, body any, out any) error {
	<-c.rateLimiter

	if err := c.ensureToken(); err != nil {
		return err
	}

	var payload io.Reader
	if body != nil {
		jsonBody, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("marshal body: %w", err)
		}
		payload = bytes.NewReader(jsonBody)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+endpoint, payload)
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	c.setAuth(req)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("execute request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return c.readError(resp)
	}

	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			return fmt.Errorf("decode response: %w", err)
		}
	}
	return nil
}

func (c *Client) get(ctx context.Context, endpoint string, opts *ListOptions, out any) error {
	debugutil.Tag("FZ-api", "GET %s waitRateLimiter", endpoint)
	tWait := time.Now()
	<-c.rateLimiter
	debugutil.Tag("FZ-api", "GET %s rateLimiterAcquired waited=%v", endpoint, time.Since(tWait))

	if err := c.ensureToken(); err != nil {
		return err
	}

	reqURL, err := url.Parse(c.baseURL + endpoint)
	if err != nil {
		return fmt.Errorf("parse url: %w", err)
	}

	q := reqURL.Query()
	opts.apply(q)
	reqURL.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(ctx, "GET", reqURL.String(), nil)
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	c.setAuth(req)
	req.Header.Set("Accept", "application/json")

	debugutil.Tag("FZ-api", "GET %s START", endpoint)
	tStart := time.Now()
	resp, err := c.httpClient.Do(req)
	elapsed := time.Since(tStart)
	if err != nil {
		debugutil.Tag("FZ-api", "GET %s END elapsed=%v err=%v", endpoint, elapsed, err)
		return fmt.Errorf("execute request: %w", err)
	}
	defer resp.Body.Close()
	debugutil.Tag("FZ-api", "GET %s END elapsed=%v status=%d", endpoint, elapsed, resp.StatusCode)

	if resp.StatusCode != http.StatusOK {
		return c.readError(resp)
	}

	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	return nil
}

func (c *Client) setAuth(req *http.Request) {
	c.mu.Lock()
	token := c.accessToken
	c.mu.Unlock()

	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
}

func (c *Client) readError(resp *http.Response) error {
	body, _ := io.ReadAll(resp.Body)
	return fmt.Errorf("api error %s: %s", resp.Status, string(body))
}
