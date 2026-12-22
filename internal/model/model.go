package model

type Event struct {
	ID         string         `json:"id"`
	Workspace  string         `json:"workspace"`
	Source     string         `json:"source"`
	Host       string         `json:"host"`
	Product    string         `json:"product"`
	User       string         `json:"user"`
	TS         string         `json:"ts"`
	Observed   string         `json:"observed"`
	Ingested   string         `json:"ingested"`
	OriginalTS string         `json:"original_ts"`
	Kind       string         `json:"kind"`
	Proc       string         `json:"proc"`
	Parent     string         `json:"parent"`
	Attrs      map[string]any `json:"attrs"`
	Hash       string         `json:"hash"`
	Locator    string         `json:"locator"`
	Schema     int            `json:"schema"`
}
type Alert struct {
	Weight      int      `json:"weight,omitempty"`
	Confidence  string   `json:"confidence,omitempty"`
	EvidenceIDs []string `json:"evidence_ids,omitempty"`
	Recommended string   `json:"recommended,omitempty"`
	ID          string   `json:"id"`
	EventID     string   `json:"event_id"`
	RuleID      string   `json:"rule_id"`
	Revision    string   `json:"revision"`
	RuleDigest  string   `json:"rule_digest,omitempty"`
	Reason      string   `json:"reason"`
}
type Case struct {
	ID          string   `json:"id"`
	Workspace   string   `json:"workspace"`
	Source      string   `json:"source"`
	Host        string   `json:"host"`
	User        string   `json:"user"`
	Start       string   `json:"start"`
	End         string   `json:"end"`
	Alerts      []Alert  `json:"alerts"`
	EventIDs    []string `json:"event_ids"`
	Version     int      `json:"version"`
	Owner       string   `json:"owner"`
	Disposition string   `json:"disposition"`
	Notes       []string `json:"notes"`
	Superseded  bool     `json:"superseded,omitempty"`
}
