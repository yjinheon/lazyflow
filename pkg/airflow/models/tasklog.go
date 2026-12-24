package models

// TaskLog is the log of one try of a task instance.
type TaskLog struct {
	Text string
	// LastError is a single line saying why the try failed: the exception, or
	// else the last message logged as an error. Empty when there is neither.
	LastError string
}

// TaskDependency is one reason Airflow gives for not scheduling a task yet.
type TaskDependency struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// TaskRef names a task within a run. A MapIndex of -1 stands for the whole task,
// which for a mapped task means all of its instances.
type TaskRef struct {
	TaskId   string
	MapIndex int
}
