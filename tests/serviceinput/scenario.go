// Package serviceinput uses the same time-shiftable synthetic records as the
// opt-in training exercise. No requests are sent to any network target.
package serviceinput

import (
	"bluesoc/internal/serviceexample"
	"time"
)

type Sample = serviceexample.Sample

func Scenario(end time.Time) []Sample { return serviceexample.Scenario(end) }
func Control(end time.Time) []Sample  { return serviceexample.Control(end) }
