package access_test

import (
	"bluesoc/internal/access"
	"fmt"
	"strings"
	"testing"
)

func TestTeamSizedPolicy(t *testing.T) {
	rows := make([]string, 1025)
	for i := range rows {
		rows[i] = account("analyst", fmt.Sprintf("member-%04d", i), fmt.Sprintf(`["fleet-lab-%02d"]`, i%20))
	}
	for _, n := range []int{1000, 1024, 1025} {
		p, err := access.Load(file(t, "["+strings.Join(rows[:n], ",")+"]"))
		if n == 1025 {
			if err == nil {
				t.Fatal("oversized policy accepted")
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		assignments := 0
		if err := p.EachGrant(func(actor, role, w string) { assignments++ }); err != nil || assignments != n {
			t.Fatal(assignments, err)
		}
	}
}
