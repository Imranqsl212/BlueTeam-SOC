package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"time"
)

// This reference uses closed-form quotas and merges periodic health rows
// per workspace. It never calls the sender's scheduler, target, payload,
// delivery, database or SSE code. Only the source digests come from the
// prepared input, after checking each independently generated ID in order.
type routePlan struct {
	records int
	digest  string
}

func eventQuota(seconds, workspace int) int {
	if workspace == 0 {
		return seconds * 40
	}
	// The first of 19 recipients gets the first leftover event.
	return (seconds*60 + 19 - workspace) / 19
}

func planSubscription(n *partition, seconds, workspace int) (routePlan, error) {
	health := seconds / 60 * devicesPerSpace
	want := eventQuota(seconds, workspace) + health
	if n.scope != spaceName(workspace) || len(n.expected) != want ||
		len(n.orderedIDs) != want || len(n.heartbeats) != health {
		return routePlan{}, errors.New("sender totals differ from independent subscription quota")
	}
	digest := sha256.New()
	var seq [devicesPerSpace]int
	position := 0
	appendID := func(device int, heartbeat bool) bool {
		seq[device]++
		id := n.devices[device].Device.ID + ":" + strconv.Itoa(seq[device])
		if position >= want || n.orderedIDs[position] != id || n.heartbeats[id] != heartbeat || n.expected[id] == "" {
			return false
		}
		appendSource(digest, id, n.expected[id])
		position++
		return true
	}
	beat := 0
	before := func(due time.Duration) bool {
		// At equal offsets the timed event precedes the health row.
		for beat < health && time.Duration(workspace+20*beat)*120*time.Millisecond < due {
			if !appendID((beat+1)%devicesPerSpace, true) {
				return false
			}
			beat++
		}
		return true
	}
	for second := range seconds {
		count := eventQuota(second+1, workspace) - eventQuota(second, workspace)
		for j := range count {
			offset, device := workspace*50, second%devicesPerSpace
			if workspace == 0 {
				offset = (j / 5) * 125
				device = (8*second + j/5) % devicesPerSpace
			}
			if !before(time.Duration(second*1000+offset)*time.Millisecond) || !appendID(device, false) {
				return routePlan{}, errors.New("sender order differs from independent subscription plan")
			}
		}
	}
	if !before(time.Duration(seconds)*time.Second) || position != want || beat != health {
		return routePlan{}, errors.New("incomplete subscription plan")
	}
	return routePlan{records: want, digest: hex.EncodeToString(digest.Sum(nil))}, nil
}

// A globally correct total cannot substitute for a missing workspace,
// duplicate subscription or a different order with the same set of IDs.
func subscriptionsMatch(nodes []*partition, seconds int) bool {
	if len(nodes) != spaces {
		return false
	}
	for index, n := range nodes {
		want := eventQuota(seconds, index) + seconds/60*devicesPerSpace
		if n.scope != spaceName(index) || len(n.streamsOpen) != streamsPerSpace || n.route.records != want || n.route.digest == "" {
			return false
		}
		for i, f := range n.streamsOpen {
			if f.scope != n.scope || f.subscriber != i+1 || f.route != n.route || !f.complete() {
				return false
			}
		}
	}
	return true
}

func (s *stream) complete() bool {
	return s.route.records > 0 && len(s.delay) == s.route.records && s.sourceDigest != "" &&
		s.sourceDigest == s.route.digest && s.duplicates+s.foreign+s.invalid+s.unexpected == 0
}
