-- Per-path ordering for quarantined candidates. No storage is mutated here.
DO $migration$
DECLARE
    relation_catalog CONSTANT NAME := 'pg_class';
    paths CONSTANT REGCLASS := to_regclass('recovery_paths');
    candidates CONSTANT REGCLASS := to_regclass('recovery_candidates');
    operations CONSTANT REGCLASS := to_regclass('recovery_operations');
    attempts CONSTANT REGCLASS := to_regclass('recovery_attempts');
BEGIN
    IF num_nonnulls(paths, candidates, operations, attempts) > 0 THEN
        IF obj_description(paths, relation_catalog) IS DISTINCT FROM 'fsm.recovery_paths.0006'
           OR obj_description(candidates, relation_catalog) IS DISTINCT FROM 'fsm.recovery_candidates.0006'
           OR obj_description(operations, relation_catalog) IS DISTINCT FROM 'fsm.recovery_operations.0006.owner'
           OR obj_description(attempts, relation_catalog) IS DISTINCT FROM 'fsm.recovery_attempts.0006' THEN
            RAISE EXCEPTION 'unexpected or incomplete recovery operations schema';
        END IF;
        RETURN;
    END IF;

    ALTER TABLE upload_versions ADD CONSTRAINT recovery_destination UNIQUE (tenant_id, destination, version_id);
    CREATE TABLE recovery_paths (
        tenant_id TEXT NOT NULL REFERENCES tenants(id),
        destination TEXT NOT NULL,
        generation BIGINT NOT NULL DEFAULT 0 CHECK (generation >= 0),
        epoch BIGINT NOT NULL DEFAULT 0 CHECK (epoch >= 0),
        tombstone BOOLEAN NOT NULL DEFAULT false,
        published_version UUID,
        PRIMARY KEY (tenant_id, destination),
        FOREIGN KEY (tenant_id, destination, published_version)
            REFERENCES upload_versions(tenant_id, destination, version_id),
        CHECK (NOT tombstone OR published_version IS NULL)
    );

    CREATE TABLE recovery_candidates (
        version_id UUID PRIMARY KEY REFERENCES scan_dlq_entries(version_id),
        tenant_id TEXT NOT NULL,
        destination TEXT NOT NULL,
        generation BIGINT NOT NULL CHECK (generation > 0),
        legal_hold BOOLEAN NOT NULL,
        retain_until TIMESTAMPTZ NOT NULL,
        expires_at TIMESTAMPTZ NOT NULL,
        state TEXT NOT NULL CHECK (state IN ('current','superseded','cancelled','expired','removed')),
        UNIQUE (tenant_id, destination, generation),
        UNIQUE (tenant_id, version_id, generation),
        FOREIGN KEY (tenant_id, destination) REFERENCES recovery_paths(tenant_id, destination),
        FOREIGN KEY (tenant_id, destination, version_id)
            REFERENCES upload_versions(tenant_id, destination, version_id)
    );
    CREATE UNIQUE INDEX recovery_one_current ON recovery_candidates (tenant_id, destination) WHERE state = 'current';

    CREATE TABLE recovery_operations (
        id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
        tenant_id TEXT NOT NULL,
        actor_id TEXT NOT NULL CHECK (btrim(actor_id) <> ''),
        action TEXT NOT NULL CHECK (action IN ('retry','restore','cancel','expire','cleanup')),
        replay_key TEXT NOT NULL CHECK (btrim(replay_key) <> ''),
        version_id UUID NOT NULL,
        generation BIGINT NOT NULL,
        epoch BIGINT NOT NULL CHECK (epoch > 0),
        outcome TEXT NOT NULL,
        -- One predicate for the unique index, resolution guard and adapter.
        owns_version BOOLEAN GENERATED ALWAYS AS (outcome IN ('claimed','uncertain')) STORED,
        CONSTRAINT recovery_action_result CHECK (
            CASE action
                WHEN 'cancel' THEN outcome = 'cancelled'
                WHEN 'expire' THEN outcome = 'expired'
                ELSE owns_version
                    OR (action = 'cleanup' AND outcome = 'removed')
                    OR (action IN ('retry','restore') AND outcome IN ('blocked','scanned'))
            END
        ),
        created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
        UNIQUE (tenant_id, actor_id, action, replay_key),
        FOREIGN KEY (tenant_id, version_id, generation)
            REFERENCES recovery_candidates(tenant_id, version_id, generation)
    );
    CREATE UNIQUE INDEX recovery_one_owner ON recovery_operations (version_id)
        WHERE owns_version;

    CREATE TABLE recovery_attempts (
        operation_id UUID NOT NULL REFERENCES recovery_operations(id),
        ordinal INTEGER NOT NULL CHECK (ordinal > 0),
        verdict TEXT NOT NULL CHECK (verdict IN ('clean','infected','unknown','error','timeout')),
        recorded_at TIMESTAMPTZ NOT NULL DEFAULT now(),
        PRIMARY KEY (operation_id, ordinal)
    );

    COMMENT ON TABLE recovery_paths IS 'fsm.recovery_paths.0006';
    COMMENT ON TABLE recovery_candidates IS 'fsm.recovery_candidates.0006';
    COMMENT ON TABLE recovery_operations IS 'fsm.recovery_operations.0006.owner';
    COMMENT ON TABLE recovery_attempts IS 'fsm.recovery_attempts.0006';
END
$migration$;

-- The original Resolve method also locks this DLQ row through UPDATE.
-- Claimants lock it before checking resolution and inserting their owner.
-- Keep ownership reads inside the guard. The resolver needs no coordinator
-- grants. Bind the lookup to the triggering table's schema, never the caller's.
CREATE OR REPLACE FUNCTION reject_owned_resolution() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $guard$
DECLARE
    busy BOOLEAN;
BEGIN
    EXECUTE format('SELECT EXISTS (SELECT 1 FROM %I.recovery_operations
                    WHERE version_id = $1 AND owns_version)', TG_TABLE_SCHEMA)
        INTO busy USING OLD.version_id;
    IF busy THEN
        RAISE lock_not_available USING MESSAGE = 'recovery version already claimed';
    END IF;
    RETURN NEW;
END
$guard$;
REVOKE ALL ON FUNCTION reject_owned_resolution() FROM PUBLIC;
REVOKE ALL ON recovery_paths, recovery_candidates, recovery_operations, recovery_attempts FROM PUBLIC;

CREATE OR REPLACE TRIGGER recovery_resolution_owner BEFORE UPDATE ON scan_dlq_entries
    FOR EACH ROW EXECUTE FUNCTION reject_owned_resolution();

-- A completed replay result and the original request identity are permanent.
CREATE OR REPLACE FUNCTION guard_recovery_history() RETURNS trigger
LANGUAGE plpgsql AS $history$
BEGIN
    IF TG_OP = 'UPDATE' AND TG_ARGV[0] = 'operation' THEN
        IF OLD.outcome = 'claimed' AND NEW.outcome <> OLD.outcome
           AND (to_jsonb(NEW) - 'outcome' - 'owns_version') = (to_jsonb(OLD) - 'outcome' - 'owns_version') THEN
            -- The action-specific CHECK restricts the possible next outcomes.
            RETURN NEW;
        END IF;
    END IF;
    RAISE check_violation USING MESSAGE = 'immutable recovery history';
END
$history$;

-- Check after generation of owns_version. A raised error rolls back the statement.
CREATE OR REPLACE TRIGGER recovery_operation_history AFTER UPDATE OR DELETE ON recovery_operations
    FOR EACH ROW EXECUTE FUNCTION guard_recovery_history('operation');
CREATE OR REPLACE TRIGGER recovery_attempt_history BEFORE UPDATE OR DELETE ON recovery_attempts
    FOR EACH ROW EXECUTE FUNCTION guard_recovery_history('attempt');
