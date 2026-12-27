package serviceinput

import (
	"bluesoc/internal/model"
	"bluesoc/internal/serviceid"
)

// FileResultRank resolves contradictory samples at the same observation
// time. An affirmative comparison cannot clear a simultaneous failure.
func FileResultRank(s string) int {
	switch s {
	case "different":
		return 3
	case "unavailable":
		return 2
	case "match":
		return 1
	}
	return 0
}

// ReadFileResult reads the minimized service observation. An ordinary
// heartbeat provides no information about an individual watched file.
func ReadFileResult(e model.Event) (label, result string, ok bool) {
	label = attribute(e, "file_label")
	result = attribute(e, "integrity")
	if !inScope(e) || e.Kind != "file_check" || attribute(e, "reader") != "linux/1" ||
		attribute(e, "resource") == "" || !serviceid.Valid(label) || FileResultRank(result) == 0 {
		return "", "", false
	}
	return label, result, true
}
