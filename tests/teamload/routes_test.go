package main

import (
	"fmt"
	"testing"
	"time"

	"bluesoc/internal/fleet"
)

func TestIndependentSubscriptions(t *testing.T) {
	const seconds = 60
	nodes := make([]*partition, spaces)
	for i := range nodes {
		n := &partition{lab: lab{scope: spaceName(i)}, expected: map[string]string{}}
		for j := range n.devices {
			n.devices[j].Device = fleet.Device{ID: fmt.Sprintf("%032x", 25*i+j), Spec: fleet.Spec{Alias: fmt.Sprintf("lab-%02d", j)}}
		}
		nodes[i] = n
	}
	if err := prepareRows(nodes, networkSchedule(seconds), 6500); err != nil {
		t.Fatal(err)
	}
	total := 0
	for i, n := range nodes {
		plan, err := planSubscription(n, seconds, i)
		if err != nil {
			t.Fatal(i, err)
		}
		n.route = plan
		for j := range streamsPerSpace {
			f := &stream{scope: n.scope, subscriber: j + 1, order: n.orderedIDs, route: plan, sourceDigest: plan.digest, delay: make([]time.Duration, plan.records)}
			n.streamsOpen = append(n.streamsOpen, f)
			total += plan.records
		}
	}
	if total != 19500 || !subscriptionsMatch(nodes, seconds) {
		t.Fatal("invalid 60-route plan")
	}
	first := nodes[0]
	first.orderedIDs[0], first.orderedIDs[1] = first.orderedIDs[1], first.orderedIDs[0]
	if _, err := planSubscription(first, seconds, 0); err == nil {
		t.Fatal("sender order accepted after substitution")
	}
	first.orderedIDs[0], first.orderedIDs[1] = first.orderedIDs[1], first.orderedIDs[0]
	copyOfFeed := first.streamsOpen[1]
	first.streamsOpen[1] = first.streamsOpen[0]
	if subscriptionsMatch(nodes, seconds) {
		t.Fatal("reused subscription accepted despite correct aggregate count")
	}
	first.streamsOpen[1] = copyOfFeed
	copyOfFeed.sourceDigest = nodes[1].route.digest
	if subscriptionsMatch(nodes, seconds) {
		t.Fatal("different sequence digest accepted")
	}
}

func TestIndependentQuotas(t *testing.T) {
	for _, tc := range []struct{ seconds, hot, records, frames int }{{60, 2425, 6500, 19500}, {600, 24250, 65000, 195000}, {3600, 145500, 390000, 1170000}} {
		beats := tc.seconds / 60 * devicesPerSpace
		var sum int
		for index := range spaces {
			n := eventQuota(tc.seconds, index) + beats
			sum += n
			if index == 0 && n != tc.hot {
				t.Fatal("wrong hot quota")
			}
		}
		if sum != tc.records || streamsPerSpace*sum != tc.frames {
			t.Fatal("wrong quota", tc.seconds)
		}
	}
}
