package team

import (
	"context"
	"database/sql"
)

func Migrate(ctx context.Context, db *sql.DB) error {
	_, err := transact(ctx, db, func(tx *sql.Tx) (int, error) {
		// Coordinate startup across independent processes on the same database.
		if _, err := tx.ExecContext(ctx, `SELECT pg_catalog.pg_advisory_xact_lock(1112298835,1)`); err != nil {
			return 0, err
		}
		// A missing version marker is only a fresh install if the target
		// namespace contains no relations. Never re-seed an existing store.
		var existing bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (
 SELECT 1 FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
 WHERE n.nspname='bluesoc_team')`).Scan(&existing); err != nil {
			return 0, err
		}
		version := 1
		if existing {
			if err := tx.QueryRowContext(ctx, `SELECT version FROM bluesoc_team.meta WHERE singleton FOR UPDATE`).Scan(&version); err != nil {
				return 0, err
			}
		}
		switch version {
		case 1:
			if !existing {
				if _, err := tx.ExecContext(ctx, schemaRoot); err != nil {
					return 0, err
				}
				if _, err := tx.ExecContext(ctx, schemaV1); err != nil {
					return 0, err
				}
			}
			if err := validateTables(ctx, tx, 1); err != nil {
				return 0, err
			}
			if _, err := tx.ExecContext(ctx, schemaV2); err != nil {
				return 0, err
			}
		case 2:
			// Check the restored audit infrastructure below, without reseeding.
		default:
			return 0, ErrStore
		}
		if err := validateTables(ctx, tx, 2); err != nil {
			return 0, err
		}
		if err := validateSequences(ctx, tx); err != nil {
			return 0, err
		}
		// In pg_trigger, 29 is an AFTER ROW trigger on insert, update and
		// delete. 34 is BEFORE STATEMENT on truncate. Check both events and
		// wiring so a partial restore cannot silently omit grant changes.
		var ready bool
		err := tx.QueryRowContext(ctx, `SELECT
 (SELECT version=2 FROM bluesoc_team.meta WHERE singleton)
 AND (SELECT count(*)=2 FROM pg_catalog.pg_trigger
  WHERE tgrelid='bluesoc_team.grants'::regclass
  AND ((tgname='grant_changes' AND tgtype=29)
    OR (tgname='grant_no_truncate' AND tgtype=34))
  AND tgqual IS NULL AND tgnargs=0 AND tgattr=''::int2vector
  AND tgfoid='bluesoc_team.audit_grant()'::regprocedure
  AND tgenabled IN ('O','A'))`).Scan(&ready)
		if err != nil || !ready {
			return 0, ErrStore
		}
		return 2, nil
	})
	return err
}

// The same catalog contract is checked by ops/team/snapshot.mjs. A question
// mark denotes a nullable column. Key numbers are PostgreSQL column positions.
const tableShape = `WITH expected(since,relation,columns,pk) AS (VALUES
 (1,'meta','singleton:bool version:int4 seeded_at:timestamptz?','{1}'),
 (1,'evidence','workspace:text digest:bytea','{1}'),
 (1,'grants','actor:text workspace:text role:text','{1,2}'),
 (1,'decisions','workspace:text case_id:text evidence:bytea version:int8 owner:text disposition:text notes:jsonb','{1,2}'),
 (1,'history','workspace:text case_id:text version:int8 actor:text role:text at:timestamptz owner:text? disposition:text? note:text?','{1,2,3}'),
 (2,'grant_audit','id:int8 workspace:text actor:text old_role:text? new_role:text? operator:text db_user:text action:text reason:text at:timestamptz','{1}'),
 (2,'retention_audit','id:int8 workspace:text operator:text at:timestamptz cutoff:timestamptz keep_days:int4 keep_latest:int4 removed:int4 digest:text','{1}')
)
SELECT NOT EXISTS (
 SELECT FROM expected e
 LEFT JOIN pg_catalog.pg_class c ON c.relnamespace='bluesoc_team'::regnamespace
  AND c.relname=e.relation AND c.relkind='r' AND c.relpersistence='p'
 WHERE e.since <= $1 AND (
  c.oid IS NULL OR e.columns IS DISTINCT FROM (
   SELECT string_agg(a.attname::text || ':' || t.typname::text || CASE WHEN a.attnotnull THEN '' ELSE '?' END,' ' ORDER BY a.attnum)
   FROM pg_catalog.pg_attribute a JOIN pg_catalog.pg_type t ON t.oid=a.atttypid
   WHERE a.attrelid=c.oid AND a.attnum>0 AND NOT a.attisdropped
   HAVING bool_and(t.typnamespace='pg_catalog'::regnamespace AND a.attgenerated=''))
  OR NOT EXISTS (
   SELECT FROM pg_catalog.pg_constraint k
   WHERE k.conrelid=c.oid AND k.contype='p' AND k.convalidated AND NOT k.condeferrable
    AND k.conkey=e.pk::smallint[])
 ))
 AND EXISTS (
  SELECT FROM pg_catalog.pg_constraint fk
  WHERE fk.conrelid='bluesoc_team.history'::regclass
   AND fk.confrelid='bluesoc_team.decisions'::regclass
   AND fk.contype='f' AND fk.convalidated AND NOT fk.condeferrable
   AND fk.conkey='{1,2}'::smallint[] AND fk.confkey='{1,2}'::smallint[]
   AND fk.confupdtype='a' AND fk.confdeltype='a'
   AND NOT EXISTS (SELECT FROM pg_catalog.pg_trigger t
      WHERE t.tgconstraint=fk.oid AND t.tgenabled NOT IN ('O','A'))
 )`

func validateTables(ctx context.Context, tx *sql.Tx, version int) error {
	var ok bool
	if err := tx.QueryRowContext(ctx, tableShape, version).Scan(&ok); err != nil || !ok {
		return ErrStore
	}
	return nil
}

// Neither nextval nor a repair is safe during startup. The next ID must
// exceed all stored IDs, including when a restore leaves is_called false.
func validateSequences(ctx context.Context, tx *sql.Tx) error {
	const q = `WITH journals(name,seq,last_value,is_called,high) AS (
 SELECT 'grant_audit','bluesoc_team.grant_audit_id_seq'::regclass,last_value,is_called,
 (SELECT coalesce(max(id),0) FROM bluesoc_team.grant_audit)
 FROM bluesoc_team.grant_audit_id_seq
 UNION ALL
 SELECT 'retention_audit','bluesoc_team.retention_audit_id_seq'::regclass,last_value,is_called,
 (SELECT coalesce(max(id),0) FROM bluesoc_team.retention_audit)
 FROM bluesoc_team.retention_audit_id_seq
)
SELECT count(*)=2 FROM journals j
 JOIN pg_catalog.pg_sequence s ON s.seqrelid=j.seq
 JOIN pg_catalog.pg_attribute a ON a.attrelid=('bluesoc_team.'||j.name)::regclass AND a.attname='id'
 WHERE a.attidentity='a' AND s.seqincrement=1 AND NOT s.seqcycle
 AND pg_get_serial_sequence('bluesoc_team.'||j.name,'id')::regclass=j.seq
 AND (j.last_value<s.seqmax OR NOT j.is_called)
 AND (j.last_value>j.high OR (j.is_called AND j.last_value=j.high))`
	var ok bool
	if err := tx.QueryRowContext(ctx, q).Scan(&ok); err != nil || !ok {
		return ErrStore
	}
	return nil
}

const schemaRoot = `CREATE SCHEMA IF NOT EXISTS bluesoc_team;
CREATE TABLE bluesoc_team.meta (
 singleton boolean PRIMARY KEY CHECK (singleton),
 version integer NOT NULL,
 seeded_at timestamptz
);
CREATE TABLE bluesoc_team.evidence (
 workspace text COLLATE "C" PRIMARY KEY CHECK (workspace ~ '^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$'),
 digest bytea NOT NULL CHECK (octet_length(digest)=32)
)`

const schemaV1 = `
CREATE TABLE bluesoc_team.grants (
 actor text COLLATE "C" NOT NULL CHECK (actor <> 'local' AND actor ~ '^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$'),
 workspace text COLLATE "C" NOT NULL CHECK (workspace ~ '^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$'),
 role text COLLATE "C" NOT NULL CHECK (role IN ('viewer','analyst','approver','admin')),
 PRIMARY KEY (actor, workspace)
);
CREATE TABLE bluesoc_team.decisions (
 workspace text COLLATE "C" NOT NULL,
 case_id text COLLATE "C" NOT NULL,
 evidence bytea NOT NULL CHECK (octet_length(evidence)=32),
 version bigint NOT NULL DEFAULT 1 CHECK (version>0),
 owner text NOT NULL DEFAULT '' CHECK (octet_length(owner)<=128),
 disposition text NOT NULL DEFAULT 'open' CHECK (disposition IN ('open','investigating','benign','escalated','closed')),
 notes jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_array_length(notes)<=100),
 PRIMARY KEY (workspace,case_id)
);
CREATE TABLE bluesoc_team.history (
 workspace text COLLATE "C" NOT NULL,
 case_id text COLLATE "C" NOT NULL,
 version bigint NOT NULL CHECK (version>1),
 actor text NOT NULL,
 role text NOT NULL CHECK (role IN ('analyst','admin')),
 at timestamptz NOT NULL DEFAULT clock_timestamp(),
 owner text,
 disposition text,
 note text,
 PRIMARY KEY (workspace,case_id,version),
 FOREIGN KEY (workspace,case_id) REFERENCES bluesoc_team.decisions (workspace,case_id),
 CHECK (owner IS NOT NULL OR disposition IS NOT NULL OR note IS NOT NULL)
);
INSERT INTO bluesoc_team.meta(singleton,version) VALUES(true,1)`

// Exclude grant writers from the first snapshot until the trigger is live.
// No grants can fall between the baseline and later change records.
const schemaV2 = `
LOCK TABLE bluesoc_team.grants IN SHARE ROW EXCLUSIVE MODE;
CREATE TABLE bluesoc_team.grant_audit (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 workspace text COLLATE "C" NOT NULL CHECK (workspace ~ '^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$'),
 actor text COLLATE "C" NOT NULL CHECK (actor <> 'local' AND actor ~ '^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$'),
 old_role text COLLATE "C" CHECK (old_role IN ('viewer','analyst','approver','admin')),
 new_role text COLLATE "C" CHECK (new_role IN ('viewer','analyst','approver','admin')),
 operator text COLLATE "C" NOT NULL,
 db_user text COLLATE "C" NOT NULL CHECK (db_user <> ''),
 action text COLLATE "C" NOT NULL CHECK (action IN ('baseline','seed','grant','change','revoke')),
 reason text NOT NULL CHECK (octet_length(reason)<=512 AND reason !~ '[[:cntrl:]]'),
 at timestamptz NOT NULL DEFAULT clock_timestamp(),
 CHECK (operator=db_user OR operator ~ '^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$'),
 CHECK ((action IN ('baseline','seed','grant') AND old_role IS NULL AND new_role IS NOT NULL)
     OR (action='change' AND old_role IS NOT NULL AND new_role IS NOT NULL AND old_role<>new_role)
     OR (action='revoke' AND old_role IS NOT NULL AND new_role IS NULL))
);
CREATE INDEX grant_audit_workspace_id ON bluesoc_team.grant_audit(workspace,id DESC);
CREATE TABLE bluesoc_team.retention_audit (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 workspace text COLLATE "C" NOT NULL CHECK (workspace ~ '^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$'),
 operator text COLLATE "C" NOT NULL CHECK (operator ~ '^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$'),
 at timestamptz NOT NULL DEFAULT clock_timestamp(),
 cutoff timestamptz NOT NULL,
 keep_days integer NOT NULL CHECK (keep_days BETWEEN 30 AND 3650),
 keep_latest integer NOT NULL CHECK (keep_latest BETWEEN 1 AND 1000),
 removed integer NOT NULL CHECK (removed>0),
 digest text COLLATE "C" NOT NULL CHECK (digest ~ '^[a-f0-9]{64}$')
);
CREATE INDEX retention_audit_workspace_id ON bluesoc_team.retention_audit(workspace,id DESC);

CREATE FUNCTION bluesoc_team.audit_grant() RETURNS trigger
 LANGUAGE plpgsql SET search_path = pg_catalog
AS $audit$
DECLARE
 event_action text;
BEGIN
 IF TG_OP='TRUNCATE' THEN
   RAISE EXCEPTION 'revoke individual grants instead of truncating' USING ERRCODE='23514';
 ELSIF TG_OP='UPDATE' THEN
   IF OLD.actor<>NEW.actor OR OLD.workspace<>NEW.workspace THEN
     RAISE EXCEPTION 'grant identity is immutable' USING ERRCODE='23514';
   END IF;
   IF OLD.role=NEW.role THEN
     RETURN NULL;
   END IF;
   event_action := 'change';
 ELSIF TG_OP='DELETE' THEN
   event_action := 'revoke';
 ELSIF current_setting('bluesoc.seed',true)='on'
     AND EXISTS (SELECT 1 FROM bluesoc_team.meta WHERE singleton AND seeded_at IS NULL) THEN
   event_action := 'seed';
 ELSE
   event_action := 'grant';
 END IF;
 INSERT INTO bluesoc_team.grant_audit(workspace,actor,old_role,new_role,operator,db_user,action,reason)
 VALUES (
   CASE WHEN TG_OP='DELETE' THEN OLD.workspace ELSE NEW.workspace END,
   CASE WHEN TG_OP='DELETE' THEN OLD.actor ELSE NEW.actor END,
   CASE WHEN TG_OP<>'INSERT' THEN OLD.role END,
   CASE WHEN TG_OP<>'DELETE' THEN NEW.role END,
   coalesce(nullif(current_setting('bluesoc.operator',true),''),session_user::text),
   session_user::text, event_action, coalesce(current_setting('bluesoc.reason',true),'')
 );
 IF NOT FOUND THEN
   RAISE EXCEPTION 'missing grant audit entry' USING ERRCODE='23514';
 END IF;
 RETURN NULL;
END;
$audit$;
CREATE TRIGGER grant_changes AFTER INSERT OR UPDATE OR DELETE ON bluesoc_team.grants
 FOR EACH ROW EXECUTE FUNCTION bluesoc_team.audit_grant();
CREATE TRIGGER grant_no_truncate BEFORE TRUNCATE ON bluesoc_team.grants
 FOR EACH STATEMENT EXECUTE FUNCTION bluesoc_team.audit_grant();

INSERT INTO bluesoc_team.grant_audit(workspace,actor,new_role,operator,db_user,action,reason)
 SELECT workspace,actor,role,session_user::text,session_user::text,'baseline',''
 FROM bluesoc_team.grants ORDER BY workspace,actor;
UPDATE bluesoc_team.meta SET version=2 WHERE singleton AND version=1;`
