// Package servicenotify implements the transactional service outbox. A target
// is local operator configuration. Only route IDs and safe delivery facts
// reach the browser. The worker never holds a SQL transaction over HTTP.
package servicenotify

type Target struct {
	Workspace string `json:"workspace"`
	Service   string `json:"service"`
	ID        string `json:"id"`
	Port      int    `json:"port"`
	Channel   string `json:"channel"`
}

// Message contains structured, application-generated facts. No free-form log
// data, notes, contacts, authentication material or request bodies are accepted.
type Message struct {
	Key      string
	CaseID   string
	Kind     string
	Rule     string
	Route    string
	Severity string
}

type Snapshot struct {
	Routes               []Route    `json:"routes"`
	Deliveries           []Delivery `json:"deliveries"`
	Total                int        `json:"total"`
	Matching             int        `json:"matching"`
	Visible              int        `json:"visible"`
	Accepted             int        `json:"accepted"`
	Paused               int        `json:"paused"`
	Unavailable          int        `json:"unavailable"`
	OldestPendingAt      string     `json:"oldest_pending_at"`
	OldestPendingSeconds int64      `json:"oldest_pending_seconds"`
	NextBefore           string     `json:"next_before"`
	Pending              int        `json:"pending"`
	Failed               int        `json:"failed"`
	Dropped              int        `json:"dropped"`
}

type Route struct {
	Receiver    string `json:"receiver"`
	Channel     string `json:"channel"`
	MinSeverity string `json:"min_severity"`
	Enabled     bool   `json:"enabled"`
}

type Delivery struct {
	ID             string `json:"id"`
	Receiver       string `json:"receiver"`
	Kind           string `json:"kind"`
	CaseID         string `json:"case_id"`
	Rule           string `json:"rule"`
	Route          string `json:"route"`
	Severity       string `json:"severity"`
	Status         string `json:"status"`
	Attempts       int    `json:"attempts"`
	RetryCount     int    `json:"retry_count"`
	Retryable      bool   `json:"retryable"`
	Reason         string `json:"reason"`
	CreatedAt      string `json:"created_at"`
	NextAt         string `json:"next_at"`
	AcceptedAt     string `json:"accepted_at"`
	AcknowledgedAt string `json:"acknowledged_at"`
	AcknowledgedBy string `json:"acknowledged_by"`
}
