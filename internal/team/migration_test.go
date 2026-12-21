package team

import (
	"context"
	"database/sql"
	"testing"
	"time"
)

// These helpers deliberately omit SQL, driver errors, and fixture data from
// failures. The harness provisions an isolated database per test.
func migrationExec(t *testing.T, db *sql.DB, stmt string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), stmt, args...); err != nil {
		t.Fatal("migration fixture statement failed")
	}
}

func migrationAssert(t *testing.T, db *sql.DB, predicate string, args ...any) {
	t.Helper()
	var ok bool
	if err := db.QueryRowContext(t.Context(), "SELECT "+predicate, args...).Scan(&ok); err != nil || !ok {
		t.Fatal("unexpected migration state")
	}
}

func existingV1(t *testing.T, db *sql.DB) {
	t.Helper()
	migrationExec(t, db, schemaRoot)
	migrationExec(t, db, schemaV1)
	migrationExec(t, db, `
 INSERT INTO bluesoc_team.grants(actor,workspace,role) VALUES
 ('first','alpha','viewer'),('first','beta','admin'),('second','alpha','analyst');
 INSERT INTO bluesoc_team.evidence(workspace,digest) VALUES ('alpha',decode(repeat('aa',32),'hex'));
 INSERT INTO bluesoc_team.decisions(workspace,case_id,evidence,version,notes)
 VALUES ('alpha','case-1',decode(repeat('bb',32),'hex'),2,'["kept"]');
 INSERT INTO bluesoc_team.history(workspace,case_id,version,actor,role,note)
 VALUES ('alpha','case-1',2,'second','analyst','kept');
 UPDATE bluesoc_team.meta SET seeded_at='2026-03-10T09:00:00Z' WHERE singleton`)
}

func TestMigrationLockAndUnknownVersion(t *testing.T) {
	ctx := t.Context()
	db, other := clients(t, ctx)
	existingV1(t, db)
	locker, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal("could not prepare migration lock")
	}
	defer locker.Rollback()
	if _, err = locker.ExecContext(ctx, `SELECT pg_catalog.pg_advisory_xact_lock(1112298835,1)`); err != nil {
		t.Fatal("could not lock migration")
	}
	blocked, stop := context.WithTimeout(ctx, 150*time.Millisecond)
	defer stop()
	if err := Migrate(blocked, other); err != context.DeadlineExceeded {
		t.Fatal("migration did not respect transaction lock and cancellation")
	}
	if err = locker.Rollback(); err != nil {
		t.Fatal("migration lock release failed")
	}
	migrationAssert(t, db, `(SELECT version=1 FROM bluesoc_team.meta WHERE singleton)`)
	for _, version := range []int{0, -1, 99} {
		migrationExec(t, db, `UPDATE bluesoc_team.meta SET version=$1`, version)
		if Migrate(ctx, other) != ErrStore {
			t.Fatal("unknown schema was accepted")
		}
		migrationAssert(t, db, `(SELECT version=$1 FROM bluesoc_team.meta WHERE singleton)`, version)
	}
}

func TestMigrationMissingMarker(t *testing.T) {
	ctx := t.Context()
	db, other := clients(t, ctx)
	existingV1(t, db)
	for _, cmd := range []string{"DELETE FROM bluesoc_team.meta", "DROP TABLE bluesoc_team.meta"} {
		migrationExec(t, db, cmd)
		if Migrate(ctx, other) != ErrStore || Seed(ctx, other, grants) != ErrStore {
			t.Fatal("attempt to bootstrap a damaged store")
		}
		migrationAssert(t, db, `(SELECT count(*)=3 FROM bluesoc_team.grants)
  AND (SELECT count(*)=1 FROM bluesoc_team.history)
  AND to_regclass('bluesoc_team.grant_audit') IS NULL`)
	}
	migrationAssert(t, db, `to_regclass('bluesoc_team.meta') IS NULL`)
}

func TestMigrationRollbackAndBaseline(t *testing.T) {
	ctx := t.Context()
	db, other := clients(t, ctx)
	existingV1(t, db)
	// Reject the final version change, after DDL, triggers, and baseline rows.
	migrationExec(t, db, `ALTER TABLE bluesoc_team.meta ADD CONSTRAINT fixture_version CHECK(version=1)`)
	if Migrate(ctx, other) != ErrStore {
		t.Fatal("expected blocked final version update")
	}
	migrationAssert(t, db, `(SELECT version=1 FROM bluesoc_team.meta WHERE singleton)
 AND to_regclass('bluesoc_team.grant_audit') IS NULL
 AND to_regclass('bluesoc_team.retention_audit') IS NULL
 AND to_regprocedure('bluesoc_team.audit_grant()') IS NULL
 AND (SELECT count(*)=0 FROM pg_trigger WHERE tgrelid='bluesoc_team.grants'::regclass AND NOT tgisinternal)
 AND (SELECT count(*)=3 FROM bluesoc_team.grants)`)
	migrationExec(t, db, `ALTER TABLE bluesoc_team.meta DROP CONSTRAINT fixture_version`)
	done := make(chan error, 2)
	for _, pool := range []*sql.DB{db, other} {
		go func() { done <- Migrate(ctx, pool) }()
	}
	check(t, <-done)
	check(t, <-done)
	check(t, Migrate(ctx, db))
	check(t, Seed(ctx, other, grants))
	migrationAssert(t, db, `(SELECT version=2 AND seeded_at='2026-03-10T09:00:00Z' FROM bluesoc_team.meta WHERE singleton)
 AND (SELECT count(*)=3 FROM bluesoc_team.grants)
 AND (SELECT count(*)=3 FROM bluesoc_team.grant_audit)
 AND NOT EXISTS(SELECT 1 FROM bluesoc_team.grants g WHERE NOT EXISTS(
  SELECT 1 FROM bluesoc_team.grant_audit a WHERE a.actor=g.actor AND a.workspace=g.workspace
  AND a.action='baseline' AND a.new_role=g.role AND a.old_role IS NULL
  AND a.operator=session_user AND a.db_user=session_user AND a.reason=''))
 AND (SELECT digest=decode(repeat('aa',32),'hex') FROM bluesoc_team.evidence WHERE workspace='alpha')
 AND (SELECT version=2 AND notes='["kept"]'::jsonb FROM bluesoc_team.decisions WHERE workspace='alpha')
 AND (SELECT version=2 AND note='kept' FROM bluesoc_team.history WHERE workspace='alpha')`)
	// Disabled journal triggers must not pass the next startup check.
	migrationExec(t, db, `ALTER TABLE bluesoc_team.grants DISABLE TRIGGER grant_changes`)
	if Migrate(ctx, other) != ErrStore {
		t.Fatal("disabled grant journal ignored")
	}
}

func TestMigrationSeedAndDirectGrantAudit(t *testing.T) {
	ctx := t.Context()
	db, other := clients(t, ctx)
	db.SetMaxOpenConns(1)
	check(t, Migrate(ctx, db))
	// A journal constraint failure must abort the complete seed and marker.
	migrationExec(t, db, `ALTER TABLE bluesoc_team.grant_audit ADD CONSTRAINT fixture_seed CHECK(actor<>'sam')`)
	if Seed(ctx, db, grants) != ErrStore {
		t.Fatal("expected seed audit failure")
	}
	migrationAssert(t, other, `(SELECT seeded_at IS NULL FROM bluesoc_team.meta)
 AND NOT EXISTS (SELECT FROM bluesoc_team.grants)
 AND NOT EXISTS (SELECT FROM bluesoc_team.grant_audit)`)
	migrationExec(t, db, `ALTER TABLE bluesoc_team.grant_audit DROP CONSTRAINT fixture_seed`)
	check(t, Seed(ctx, db, grants))
	check(t, Seed(ctx, other, grants))
	migrationAssert(t, other, `(SELECT count(*)=$1 AND bool_and(action='seed'
 AND old_role IS NULL AND new_role IS NOT NULL AND operator=session_user AND db_user=session_user AND reason='')
 FROM bluesoc_team.grant_audit)`, len(grants))
	migrationExec(t, db, `INSERT INTO bluesoc_team.grants(actor,workspace,role) VALUES('fixture','new','viewer')`)
	// SET LOCAL context must expire when the change commits, even when the
	// same connection is reused by an unattributed SQL client.
	migrationExec(t, db, `BEGIN;
 SELECT set_config('bluesoc.operator','maintainer',true),set_config('bluesoc.reason','fixture review',true);
 UPDATE bluesoc_team.grants SET role='analyst' WHERE workspace='new';
 COMMIT`)
	migrationExec(t, db, `UPDATE bluesoc_team.grants SET role=role WHERE workspace='new'`)
	migrationExec(t, db, `DELETE FROM bluesoc_team.grants WHERE workspace='new'`)
	migrationAssert(t, other, `(SELECT array_agg(action ORDER BY id)=ARRAY['grant','change','revoke']
 AND count(*)=3 AND bool_and(db_user=session_user AND actor='fixture' AND at IS NOT NULL)
 AND bool_and(CASE action
  WHEN 'grant' THEN old_role IS NULL AND new_role='viewer' AND operator=session_user AND reason=''
  WHEN 'change' THEN old_role='viewer' AND new_role='analyst' AND operator='maintainer' AND reason='fixture review'
  WHEN 'revoke' THEN old_role='analyst' AND new_role IS NULL AND operator=session_user AND reason=''
  ELSE false END)
 FROM bluesoc_team.grant_audit WHERE workspace='new')`)
}

func TestMigrationRejectsUnauditableChanges(t *testing.T) {
	ctx := t.Context()
	db, other := clients(t, ctx)
	check(t, Migrate(ctx, db))
	check(t, Seed(ctx, db, grants))
	for i, stmt := range []string{
		`UPDATE bluesoc_team.grants SET actor='replaced' WHERE actor='sam'`,
		`UPDATE bluesoc_team.grants SET workspace='other',role='viewer' WHERE actor='sam'`,
		`TRUNCATE TABLE bluesoc_team.grants`,
		`SELECT set_config('bluesoc.reason',repeat('x',513),true); DELETE FROM bluesoc_team.grants`,
		`SELECT set_config('bluesoc.reason','x'||chr(10),true); DELETE FROM bluesoc_team.grants`,
		`SELECT set_config('bluesoc.operator','invalid name',true); DELETE FROM bluesoc_team.grants`,
	} {
		if _, err := db.ExecContext(ctx, stmt); err == nil {
			t.Fatalf("expected rejected change %d", i)
		}
	}
	migrationExec(t, db, `ALTER TABLE bluesoc_team.grant_audit ADD CONSTRAINT fixture_change CHECK(action='seed')`)
	for i, stmt := range []string{
		`UPDATE bluesoc_team.grants SET role='viewer' WHERE actor='sam'`,
		`DELETE FROM bluesoc_team.grants WHERE actor='sam'`,
		`INSERT INTO bluesoc_team.grants(actor,workspace,role) VALUES('other','alpha','viewer')`,
	} {
		if _, err := db.ExecContext(ctx, stmt); err == nil {
			t.Fatalf("expected journal failure %d", i)
		}
	}
	// A zero-row insert must abort the mutation too, even without a SQL error.
	migrationExec(t, db, `ALTER TABLE bluesoc_team.grant_audit DROP CONSTRAINT fixture_change;
 CREATE FUNCTION bluesoc_team.skip_fixture_entry() RETURNS trigger LANGUAGE plpgsql
 AS $$ BEGIN RETURN NULL; END $$;
 CREATE TRIGGER skip_fixture_entry BEFORE INSERT ON bluesoc_team.grant_audit
 FOR EACH ROW EXECUTE FUNCTION bluesoc_team.skip_fixture_entry()`)
	if _, err := db.ExecContext(ctx, `DELETE FROM bluesoc_team.grants WHERE actor='sam'`); err == nil {
		t.Fatal("unaudited grant deletion committed")
	}
	migrationAssert(t, other, `(SELECT count(*)=$1 FROM bluesoc_team.grants)
 AND (SELECT count(*)=$1 FROM bluesoc_team.grant_audit)
 AND (SELECT role='admin' FROM bluesoc_team.grants WHERE actor='sam' AND workspace='blue')`, len(grants))
}

func TestMigrationRetentionConstraints(t *testing.T) {
	ctx := t.Context()
	db, _ := clients(t, ctx)
	check(t, Migrate(ctx, db))
	const stmt = `INSERT INTO bluesoc_team.retention_audit(workspace,operator,cutoff,keep_days,keep_latest,removed,digest)
 VALUES('alpha','maintainer',clock_timestamp(),$1,$2,$3,repeat('a',$4::integer))`
	for _, args := range [][4]int{{29, 1, 1, 64}, {3651, 1, 1, 64}, {30, 0, 1, 64}, {30, 1001, 1, 64}, {30, 1, 0, 64}, {30, 1, 1, 63}} {
		if _, err := db.ExecContext(ctx, stmt, args[0], args[1], args[2], args[3]); err == nil {
			t.Fatal("invalid retention metadata accepted")
		}
	}
	migrationExec(t, db, stmt, 30, 1, 1, 64)
	migrationExec(t, db, stmt, 3650, 1000, 1, 64)
	migrationAssert(t, db, `(SELECT count(*)=2 AND count(at)=2 FROM bluesoc_team.retention_audit)`)
}

func TestMigrationRejectsPartialV1(t *testing.T) {
	for name, statement := range map[string]string{
		"missing evidence":    "DROP TABLE bluesoc_team.evidence",
		"missing owner":       "ALTER TABLE bluesoc_team.decisions DROP COLUMN owner",
		"wrong type":          "ALTER TABLE bluesoc_team.history ALTER COLUMN version TYPE integer",
		"wrong nullability":   "ALTER TABLE bluesoc_team.decisions ALTER COLUMN notes DROP NOT NULL",
		"missing history key": "ALTER TABLE bluesoc_team.history DROP CONSTRAINT history_pkey",
		"wrong grants key":    "ALTER TABLE bluesoc_team.grants DROP CONSTRAINT grants_pkey, ADD PRIMARY KEY (workspace,actor)",
		"missing foreign key": "ALTER TABLE bluesoc_team.history DROP CONSTRAINT history_workspace_case_id_fkey",
		"unvalidated foreign key": `ALTER TABLE bluesoc_team.history DROP CONSTRAINT history_workspace_case_id_fkey;
		 ALTER TABLE bluesoc_team.history ADD FOREIGN KEY (workspace,case_id) REFERENCES bluesoc_team.decisions NOT VALID`,
	} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			db, other := clients(t, ctx)
			existingV1(t, db)
			migrationExec(t, db, statement)
			if Migrate(ctx, other) != ErrStore {
				t.Fatal("incomplete v1 store accepted")
			}
			migrationAssert(t, db, `(SELECT version=1 FROM bluesoc_team.meta WHERE singleton)
 AND (SELECT count(*)=3 FROM bluesoc_team.grants)
 AND (SELECT count(*)=1 FROM bluesoc_team.history)
 AND to_regclass('bluesoc_team.grant_audit') IS NULL
 AND to_regclass('bluesoc_team.retention_audit') IS NULL
 AND to_regprocedure('bluesoc_team.audit_grant()') IS NULL`)
			if name == "missing evidence" {
				migrationAssert(t, db, `to_regclass('bluesoc_team.evidence') IS NULL`)
			} else {
				migrationAssert(t, db, `(SELECT digest=decode(repeat('aa',32),'hex') FROM bluesoc_team.evidence WHERE workspace='alpha')`)
			}
		})
	}
}

func TestMigrationRejectsPartialV2(t *testing.T) {
	for name, statement := range map[string]string{
		"column restricted trigger": `DROP TRIGGER grant_changes ON bluesoc_team.grants;
 CREATE TRIGGER grant_changes AFTER INSERT OR UPDATE OF role OR DELETE ON bluesoc_team.grants
 FOR EACH ROW EXECUTE FUNCTION bluesoc_team.audit_grant()`,
		"missing history note":  "ALTER TABLE bluesoc_team.history DROP COLUMN note",
		"missing audit reason":  "ALTER TABLE bluesoc_team.grant_audit DROP COLUMN reason",
		"missing retention key": "ALTER TABLE bluesoc_team.retention_audit DROP CONSTRAINT retention_audit_pkey",
		"missing foreign key":   "ALTER TABLE bluesoc_team.history DROP CONSTRAINT history_workspace_case_id_fkey",
		"identity changed":      "ALTER TABLE bluesoc_team.grant_audit ALTER COLUMN id SET GENERATED BY DEFAULT",
	} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			db, other := clients(t, ctx)
			existingV1(t, db)
			check(t, Migrate(ctx, db))
			migrationExec(t, db, statement)
			if Migrate(ctx, other) != ErrStore {
				t.Fatal("incomplete v2 store accepted")
			}
			migrationAssert(t, db, `(SELECT version=2 FROM bluesoc_team.meta WHERE singleton)
 AND (SELECT count(*)=3 FROM bluesoc_team.grants)
 AND (SELECT count(*)=3 FROM bluesoc_team.grant_audit WHERE action='baseline')`)
		})
	}
}

func TestMigrationIdentityContinuity(t *testing.T) {
	ctx := t.Context()
	db, other := clients(t, ctx)
	existingV1(t, db)
	check(t, Migrate(ctx, db))
	migrationExec(t, db, `INSERT INTO bluesoc_team.retention_audit(workspace,operator,cutoff,keep_days,keep_latest,removed,digest)
 VALUES('alpha','maintainer',clock_timestamp(),30,1,1,repeat('a',64))`)
	for _, seq := range []string{"bluesoc_team.grant_audit_id_seq", "bluesoc_team.retention_audit_id_seq"} {
		for _, test := range []struct {
			last   int64
			called bool
			want   error
		}{
			{1, false, ErrStore},
			{9223372036854775807, true, ErrStore},
			{9007199254740993, false, nil},
			{9007199254740993, true, nil},
		} {
			migrationExec(t, db, "SELECT setval($1::regclass,$2,$3)", seq, test.last, test.called)
			if Migrate(ctx, other) != test.want {
				t.Fatal("incorrect identity continuity check")
			}
			migrationAssert(t, db, "(SELECT last_value=$1 AND is_called=$2 FROM "+seq+")", test.last, test.called)
		}
	}
	migrationExec(t, db, "SELECT setval('bluesoc_team.grant_audit_id_seq',2,true)")
	if Migrate(ctx, other) != ErrStore {
		t.Fatal("startup accepted a called sequence below the last ID")
	}
	migrationExec(t, db, "SELECT setval('bluesoc_team.grant_audit_id_seq',3,true)")
	check(t, Migrate(ctx, other))
}
