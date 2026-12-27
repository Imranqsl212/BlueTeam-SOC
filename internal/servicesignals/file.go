package servicesignals

import (
	"time"

	"bluesoc/internal/model"
	"bluesoc/internal/serviceinput"
)

type filePoint struct {
	at         time.Time
	id, result string
}

func (p filePoint) after(other filePoint) bool {
	if !p.at.Equal(other.at) {
		return p.at.After(other.at)
	}
	if p.result != other.result {
		return serviceinput.FileResultRank(p.result) > serviceinput.FileResultRank(other.result)
	}
	return p.id > other.id
}

const fileNext = "Check the approved release, deployment time and file access with the service owner."

func (p filePoint) finding(subject string) Finding {
	reason := "The observed file digest differs from the approved value."
	switch p.result {
	case "unavailable":
		reason = "The approved file could not be checked."
	case "match":
		reason = "A later file observation matched the approved digest."
	}
	f := record(FileReview, subject, "medium", reason, fileNext, model.Event{ID: p.id}, p.at)
	f.Active = p.result != "match"
	return f
}
