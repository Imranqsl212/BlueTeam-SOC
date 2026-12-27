package ingest

import (
	"errors"
	"time"

	"bluesoc/internal/model"
)

// ReplayLine reconstructs one already-cleaned row for snapshot checks with
// the original receipt and ordinal. It uses exactly the import decoder,
// without allocating a full scanner buffer for every individual record.
func ReplayLine(raw []byte, workspace, source, receipt string, ordinal int) (model.Event, error) {
	if len(raw) == 0 || len(raw) > MaxRowBytes || !validID(workspace) || !validID(source) || ordinal < 1 {
		return model.Event{}, errors.New("invalid stored event coordinates")
	}
	if _, err := time.Parse(time.RFC3339Nano, receipt); err != nil {
		return model.Event{}, errors.New("invalid stored event receipt")
	}
	return normalize(raw, Settings{Workspace: workspace, Source: source}, receipt, ordinal)
}
