package api

import (
	"context"
	"fmt"

	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

const endpointBackfills = "/api/v2/backfills"

// ListBackfills returns backfills for a dag_id (optional). Pass empty dagId to list all.
func (c *Client) ListBackfills(ctx context.Context, dagId string, opts *ListOptions) (*models.BackfillCollection, error) {
	var out models.BackfillCollection
	path := endpointBackfills
	if dagId != "" {
		path += "?dag_id=" + dagId
	}
	if err := c.get(ctx, path, opts, &out); err != nil {
		return nil, fmt.Errorf("list backfills: %w", err)
	}
	return &out, nil
}

func (c *Client) CancelBackfill(ctx context.Context, id int) error {
	return c.backfillAction(ctx, id, "cancel")
}

func (c *Client) PauseBackfill(ctx context.Context, id int) error {
	return c.backfillAction(ctx, id, "pause")
}

func (c *Client) UnpauseBackfill(ctx context.Context, id int) error {
	return c.backfillAction(ctx, id, "unpause")
}

func (c *Client) backfillAction(ctx context.Context, id int, action string) error {
	return c.put(ctx, fmt.Sprintf("%s/%d/%s", endpointBackfills, id, action), nil, nil)
}

func (c *Client) DryRunBackfill(ctx context.Context, body models.BackfillRequest) (*models.DryRunResponse, error) {
	var out models.DryRunResponse
	if err := c.query(ctx, endpointBackfills+"/dry_run", body, &out); err != nil {
		return nil, fmt.Errorf("dry run: %w", err)
	}
	return &out, nil
}
