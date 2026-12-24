package api

import (
	"context"
	"fmt"
	"net/url"
	"slices"

	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

const (
	endpointAssetEvents   = "/api/v2/assets/events"
	endpointUpstreamAsset = "/api/v2/dags/%s/dagRuns/%s/upstreamAssetEvents"
	endpointImportErrors  = "/api/v2/importErrors"
)

// GetTriggeringEvents returns the asset events that triggered a run. A run that was
// not triggered by an asset has none.
func (c *Client) GetTriggeringEvents(ctx context.Context, dagId, runId string) ([]models.AssetEvent, error) {
	var out models.AssetEventCollection
	endpoint := fmt.Sprintf(endpointUpstreamAsset, url.PathEscape(dagId), url.PathEscape(runId))
	if err := c.get(ctx, endpoint, nil, &out); err != nil {
		return nil, err
	}
	slices.SortFunc(out.AssetEvents, func(a, b models.AssetEvent) int { return a.Timestamp.Compare(b.Timestamp) })
	return out.AssetEvents, nil
}

// GetEventsOfRun returns the asset events the tasks of a run produced, each with the
// runs it triggered.
func (c *Client) GetEventsOfRun(ctx context.Context, dagId, runId string) (*models.AssetEventCollection, error) {
	var out models.AssetEventCollection
	query := url.Values{"source_dag_id": {dagId}, "source_run_id": {runId}}
	if err := c.get(ctx, endpointAssetEvents+"?"+query.Encode(), &ListOptions{Limit: PageSize}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetImportErrors returns the DAG files that Airflow could not load, latest first.
func (c *Client) GetImportErrors(ctx context.Context) (*models.ImportErrorCollection, error) {
	var out models.ImportErrorCollection
	if err := c.get(ctx, endpointImportErrors, &ListOptions{Limit: PageSize, OrderBy: "-timestamp"}, &out); err != nil {
		return nil, err
	}
	out.More = out.TotalEntries > PageSize
	return &out, nil
}
