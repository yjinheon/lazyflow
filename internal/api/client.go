package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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
	EndpointDAGs          = "/api/v2/dags"
	EndpointDAGRuns       = "/api/v2/dags/%s/dagRuns"
	EndpointAllDAGRuns    = "/api/v2/dags/~/dagRuns"
	EndpointTaskInstances = "/api/v2/dags/%s/dagRuns/%s/taskInstances"
	EndpointTasks         = "/api/v2/dags/%s/tasks"
	EndpointTaskLogs      = "/api/v2/dags/%s/dagRuns/%s/taskInstances/%s/logs/%d"
	EndpointHealth        = "/api/v2/monitor/health"
	EndpointDAGSource     = "/api/v2/dagSources/%s"
	EndpointConfig        = "/api/v2/config"
	EndpointConnections   = "/api/v2/connections"
	EndpointVariables     = "/api/v2/variables"
	EndpointAuthToken     = "/auth/token"
	EndpointBackfills     = "/api/v2/backfills"
	EndpointDAGDetails    = "/api/v2/dags/%s/details"
	EndpointPools         = "/api/v2/pools"
)

type Client struct {
	baseURL     string
	httpClient  *http.Client
	username    string
	password    string
	rateLimiter <-chan time.Time
	readOnly    bool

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
	ReadOnly bool // refuse every request that changes something
}

// ErrReadOnly answers requests that a read-only client did not send.
var ErrReadOnly = errors.New("read-only mode, nothing was sent")

func NewClient(cfg ClientConfig) *Client {
	timeout := cfg.Timeout
	if timeout == 0 {
		timeout = 30 * time.Second
	}

	c := &Client{
		baseURL:  cfg.BaseURL,
		username: cfg.Username,
		password: cfg.Password,
		readOnly: cfg.ReadOnly,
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
	RunAfterLte time.Time
	// LogicalDateGte and Lte leave out runs without a logical date.
	LogicalDateGte time.Time
	LogicalDateLte time.Time
	// RunTypes filters dag runs by type (e.g. "backfill"). Empty = no filter.
	RunTypes []string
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
	for _, t := range o.RunTypes {
		q.Add("run_type", t)
	}
	for name, t := range map[string]time.Time{
		"run_after_gte": o.RunAfterGte, "run_after_lte": o.RunAfterLte,
		"logical_date_gte": o.LogicalDateGte, "logical_date_lte": o.LogicalDateLte,
		"start_date_gte": o.StartDateGte, "updated_at_gte": o.UpdatedAtGte,
	} {
		if !t.IsZero() {
			q.Set(name, t.UTC().Format(time.RFC3339))
		}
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

// GetDAGRun returns one run as it is now.
func (c *Client) GetDAGRun(ctx context.Context, dagId, runId string) (*models.DAGRun, error) {
	var out models.DAGRun
	endpoint := fmt.Sprintf(EndpointDAGRuns, url.PathEscape(dagId)) + "/" + url.PathEscape(runId)
	if err := c.get(ctx, endpoint, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetDAGDetails returns a DAG with its start and end date.
func (c *Client) GetDAGDetails(ctx context.Context, dagId string) (*models.DAGDetails, error) {
	var out models.DAGDetails
	if err := c.get(ctx, fmt.Sprintf(EndpointDAGDetails, url.PathEscape(dagId)), nil, &out); err != nil {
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

// ---------- Task Logs ----------

// GetTaskLogs fetches one try's log. mapIndex is -1 for unmapped tasks, and
// tryNumber defaults to 1 if <= 0.
func (c *Client) GetTaskLogs(ctx context.Context, dagId, runId, taskId string, mapIndex, tryNumber int) (models.TaskLog, error) {
	debugutil.Tag("FZ-api", "GET TaskLogs waitRateLimiter")
	tWait := time.Now()
	<-c.rateLimiter
	debugutil.Tag("FZ-api", "GET TaskLogs rateLimiterAcquired waited=%v", time.Since(tWait))

	if err := c.ensureToken(); err != nil {
		return models.TaskLog{}, err
	}

	if tryNumber <= 0 {
		tryNumber = 1
	}

	endpoint := fmt.Sprintf(EndpointTaskLogs, dagId, runId, taskId, tryNumber)
	reqURL := fmt.Sprintf("%s%s?map_index=%d", c.baseURL, endpoint, mapIndex)

	req, err := http.NewRequestWithContext(ctx, "GET", reqURL, nil)
	if err != nil {
		return models.TaskLog{}, fmt.Errorf("create request: %w", err)
	}
	c.setAuth(req)
	req.Header.Set("Accept", "application/json")

	debugutil.Tag("FZ-api", "GET %s START", endpoint)
	tStart := time.Now()
	resp, err := c.httpClient.Do(req)
	if err != nil {
		debugutil.Tag("FZ-api", "GET %s END elapsed=%v err=%v", endpoint, time.Since(tStart), err)
		return models.TaskLog{}, fmt.Errorf("execute request: %w", err)
	}
	defer resp.Body.Close()
	debugutil.Tag("FZ-api", "GET %s END elapsed=%v status=%d", endpoint, time.Since(tStart), resp.StatusCode)

	if resp.StatusCode != http.StatusOK {
		return models.TaskLog{}, c.readError(resp)
	}

	// Airflow 3 returns JSON:
	// {"content":[{"event":"...","timestamp":"...","level":"info","logger":"task"}, ...]}
	var logResp struct {
		Content []logEntry `json:"content"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&logResp); err != nil {
		return models.TaskLog{}, fmt.Errorf("decode log response: %w", err)
	}

	return renderTaskLog(logResp.Content), nil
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

func (c *Client) CreateBackfill(ctx context.Context, body models.BackfillRequest) (*models.BackfillResponse, error) {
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

// ReadOnly reports whether the client refuses to change anything.
func (c *Client) ReadOnly() bool { return c.readOnly }

// send issues a write request, unless the client is read-only.
func (c *Client) send(ctx context.Context, method, endpoint string, body any, out any) error {
	if c.readOnly {
		return ErrReadOnly
	}
	return c.exchange(ctx, method, endpoint, body, out)
}

// query is a POST that changes nothing: a dry run or a filter too long for a URL.
func (c *Client) query(ctx context.Context, endpoint string, body any, out any) error {
	return c.exchange(ctx, http.MethodPost, endpoint, body, out)
}

// exchange sends a body and decodes the answer. A nil body sends no payload; a nil
// out discards the response. Use it through send or query only.
func (c *Client) exchange(ctx context.Context, method, endpoint string, body any, out any) error {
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

// StatusError is an answer of Airflow that reports a failure.
type StatusError struct {
	Code   int
	Status string
	Body   string
}

func (e *StatusError) Error() string { return fmt.Sprintf("api error %s: %s", e.Status, e.Body) }

func (c *Client) readError(resp *http.Response) error {
	body, _ := io.ReadAll(resp.Body)
	return &StatusError{Code: resp.StatusCode, Status: resp.Status, Body: string(body)}
}
