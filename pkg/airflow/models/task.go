package models

type Task struct {
	TaskId            string   `json:"task_id"`
	Owner             string   `json:"owner"`
	Operator          string   `json:"operator_name"`
	Pool              string   `json:"pool"`
	Queue             string   `json:"queue"`
	DownstreamTaskIds []string `json:"downstream_task_ids"`
	UpstreamTaskIds   []string `json:"upstream_task_ids"`
	TriggerRule       string   `json:"trigger_rule"`
	Retries           float64  `json:"retries"`
	DependsOnPast     bool     `json:"depends_on_past"`
}

type TaskCollection struct {
	Tasks        []Task `json:"tasks"`
	TotalEntries int    `json:"total_entries"`
}

// LinkUpstream fills UpstreamTaskIds in place by inverting DownstreamTaskIds:
// Airflow 3's task endpoint only reports the downstream direction.
func LinkUpstream(tasks []Task) {
	index := make(map[string]int, len(tasks))
	for i := range tasks {
		index[tasks[i].TaskId] = i
		tasks[i].UpstreamTaskIds = nil
	}
	for i := range tasks {
		for _, down := range tasks[i].DownstreamTaskIds {
			if j, ok := index[down]; ok {
				tasks[j].UpstreamTaskIds = append(tasks[j].UpstreamTaskIds, tasks[i].TaskId)
			}
		}
	}
}
