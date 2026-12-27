package app

import (
	"context"
	"database/sql"

	"bluesoc/internal/access"
	"bluesoc/internal/detect"
	"bluesoc/internal/ruleimpact"
)

// Keep the Data page and file CLI clients on the same saved-example gate.
// Their old snapshot did not bind the author, labels or active rule.
func revisionGuard(ctx context.Context, tx *sql.Tx, w string, base, candidate *detect.Rule, text string) (string, bool, error) {
	tests, limited, err := impactInventory(ctx, tx, w, "", false, base.ID)
	if err != nil {
		return "", false, err
	}
	actor, role := serviceActor(ctx)
	f, err := latestFileRule(tx, w)
	if err != nil {
		return "", false, err
	}
	digest := hash(encode([]any{w, actor, role, access.MayCreate(ctx), f.Change, base.Digest, candidate.Digest, tests, limited, detect.EngineVersion, detect.MappingVersion, ruleimpact.CoverageVersion}))
	if base.Digest == candidate.Digest {
		return digest, false, nil
	}
	if limited || len(tests) > 0 && candidate.ID != base.ID {
		return digest, true, nil
	}
	for _, t := range tests {
		_, ev, err := frozen(tx, w, t.ID)
		if err != nil {
			return "", false, err
		}
		if hash(encode(ev)) != t.Snapshot {
			return digest, true, nil
		}
		report, err := ruleimpact.Compare(ctx, ruleimpact.Input{Workspace: w, Base: t.Rule, Candidate: text, Events: ev, Positive: t.Positive, Negative: t.Negative})
		if err != nil {
			return "", false, err
		}
		if report.Status != ruleimpact.Pass {
			return digest, true, nil
		}
	}
	return digest, false, nil
}
