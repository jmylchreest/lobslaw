package types

// RoutineHistory projects dispatch evidence without merging the two schedulers' rules.
type RoutineHistory struct {
	ID       string              `json:"id"`
	Source   string              `json:"source"`
	Owner    string              `json:"owner"`
	Bot      string              `json:"bot"`
	Team     string              `json:"team,omitempty"`
	Title    string              `json:"title"`
	Timezone string              `json:"timezone"`
	Schedule string              `json:"schedule"`
	NextRun  string              `json:"nextRun,omitempty"`
	Paused   bool                `json:"paused"`
	History  []RoutineOccurrence `json:"history"`
}

// RoutineOccurrence keeps dispatch, execution, approval and delivery evidence distinct.
type RoutineOccurrence struct {
	At        string `json:"at"`
	Outcome   string `json:"outcome"`
	Manual    bool   `json:"manual,omitempty"`
	Job       string `json:"job,omitempty"`
	Inbox     string `json:"inbox,omitempty"`
	Task      string `json:"task,omitempty"`
	Execution string `json:"execution"`
	Approval  string `json:"approval"`
	Delivery  string `json:"delivery"`
}
