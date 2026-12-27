package app

import (
	"database/sql"
	"reflect"
	"testing"

	"bluesoc/internal/ruleimpact"
)

// Older releases have either no explicit coverage stamp or an earlier stamp.
// Simulate both on a passing check. Leave the current binding in place to
// require a separate version gate, even for a matching draft and test set.
func TestImpactOlderReviewRemainsReadableWithoutConfirmation(t *testing.T) {
	for _, previous := range []string{"", "rule-coverage/2"} {
		t.Run("previous="+previous, func(t *testing.T) {
			s := automationStore(t)
			in, _ := impactDemo(t, s)
			original := runImpact(t, s, Demo, in)
			if original.Coverage != ruleimpact.CoverageVersion || original.NeedsRecheck || original.Token == "" {
				t.Fatal("current check is missing its evidence policy or confirmation")
			}
			err := s.transaction(t.Context(), func(tx *sql.Tx) error {
				rec, err := impactByID(tx, Demo, original.ID)
				if err != nil {
					return err
				}
				rec.Check.Coverage = previous
				return saveImpact(tx, rec)
			})
			if err != nil {
				t.Fatal(err)
			}
			saved := func() [2]string {
				var raw [2]string
				err := s.DB.QueryRow(`SELECT data,(SELECT data FROM history WHERE w=?1 AND case_id='@impact-index') FROM history WHERE w=?1 AND case_id=?2`, Demo, "@impact:"+original.ID).Scan(&raw[0], &raw[1])
				if err != nil {
					t.Fatal(err)
				}
				return raw
			}
			before := saved()
			var index []impactSummary
			fileAPI(t, s, Demo, "GET", "rule-impact", nil, "", 200, &index)
			var read impactCheck
			fileAPI(t, s, Demo, "GET", "rule-impact/"+original.ID, nil, "", 200, &read)
			if len(index) != 1 || !index[0].NeedsRecheck || index[0] != read.impactSummary || read.Token != "" {
				t.Fatal("an outdated review is still offered for confirmation")
			}
			expected := original
			expected.Coverage, expected.Token, expected.NeedsRecheck = previous, "", true
			if !reflect.DeepEqual(read, expected) {
				t.Fatal("the original evidence or decision was lost")
			}
			activateImpact(t, s, Demo, original, 409)
			if saved() != before {
				t.Fatal("read or refused confirmation rewrote the archived check")
			}
			fresh := runImpact(t, s, Demo, in)
			if fresh.NeedsRecheck || fresh.Token == "" || fresh.Token == original.Token || !reflect.DeepEqual(fresh.Report, original.Report) {
				t.Fatal("fresh comparison should restore eligibility on the same evidence")
			}
			var prior impactCheck
			fileAPI(t, s, Demo, "GET", "rule-impact/"+original.ID, nil, "", 200, &prior)
			if prior.NeedsRecheck || prior.Stage != "superseded" || prior.Token != "" {
				t.Fatal("superseded checks do not require a decision")
			}
			activateImpact(t, s, Demo, fresh, 200)
			activateImpact(t, s, Demo, fresh, 409)
		})
	}
}
