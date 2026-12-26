-- Per-path ordering for quarantined candidates. No storage is mutated here.
DO $migration$
DECLARE
    paths CONSTANT REGCLASS := to_regclass('recovery_paths');
    candidates CONSTANT REGCLASS := to_regclass('recovery_candidates');
    operations CONSTANT REGCLASS := to_regclass('recovery_operations');
    attempts CONSTANT REGCLASS := to_regclass('recovery_attempts');
BEGIN
    IF num_nonnulls(paths, candidates, operations, attempts) > 0 THEN
        IF obj_description(paths, 'pg_class') IS DISTINCT FROM 'fsm.recovery_paths.0006'
           OR obj_description(candidates, 'pg_class') IS DISTINCT FROM 'fsm.recovery_candidates.0006'
           OR obj_description(operations, 'pg_class') IS DISTINCT FROM 'fsm.recovery_operations.0006'
           OR obj_description(attempts, 'pg_class') IS DISTINCT FROM 'fsm.recovery_attempts.0006' THEN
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
        outcome TEXT NOT NULL CHECK (outcome IN ('claimed','uncertain','cancelled','expired','removed','blocked','scanned')),
        created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
        UNIQUE (tenant_id, actor_id, action, replay_key),
        FOREIGN KEY (tenant_id, version_id, generation)
            REFERENCES recovery_candidates(tenant_id, version_id, generation)
    );
    CREATE UNIQUE INDEX recovery_one_owner ON recovery_operations (version_id)
        WHERE outcome IN ('claimed','uncertain');

    CREATE TABLE recovery_attempts (
        operation_id UUID NOT NULL REFERENCES recovery_operations(id),
        ordinal INTEGER NOT NULL CHECK (ordinal > 0),
        verdict TEXT NOT NULL CHECK (verdict IN ('clean','infected','unknown','error','timeout')),
        recorded_at TIMESTAMPTZ NOT NULL DEFAULT now(),
        PRIMARY KEY (operation_id, ordinal)
    );

    COMMENT ON TABLE recovery_paths IS 'fsm.recovery_paths.0006';
    COMMENT ON TABLE recovery_candidates IS 'fsm.recovery_candidates.0006';
    COMMENT ON TABLE recovery_operations IS 'fsm.recovery_operations.0006';
    COMMENT ON TABLE recovery_attempts IS 'fsm.recovery_attempts.0006';
END
$migration$;

-- The original Resolve method also locks this DLQ row through UPDATE.
-- Claimants lock it before checking resolution and inserting their owner.
CREATE OR REPLACE FUNCTION reject_owned_resolution() RETURNS trigger
LANGUAGE plpgsql AS $guard$
BEGIN
    IF EXISTS (SELECT 1 FROM recovery_operations
               WHERE version_id = OLD.version_id AND outcome IN ('claimed','uncertain')) THEN
        RAISE lock_not_available USING MESSAGE = 'recovery version already claimed';
    END IF;
    RETURN NEW;
END
$guard$;

CREATE OR REPLACE TRIGGER recovery_resolution_owner BEFORE UPDATE ON scan_dlq_entries
    FOR EACH ROW EXECUTE FUNCTION reject_owned_resolution();

-- A completed replay result and the original request identity are permanent.
CREATE OR REPLACE FUNCTION guard_recovery_history() RETURNS trigger
LANGUAGE plpgsql AS $history$
BEGIN
    IF TG_OP = 'UPDATE' AND TG_ARGV[0] = 'operation' THEN
        IF OLD.outcome = 'claimed' AND NEW.outcome <> OLD.outcome
           AND (to_jsonb(NEW) - 'outcome') = (to_jsonb(OLD) - 'outcome')
           AND (NEW.outcome = 'uncertain'
                OR (OLD.action = 'cleanup' AND NEW.outcome = 'removed')
                OR (OLD.action IN ('retry','restore') AND NEW.outcome IN ('blocked','scanned'))) THEN
            RETURN NEW;
        END IF;
    END IF;
    RAISE check_violation USING MESSAGE = 'immutable recovery history';
END
$history$;

CREATE OR REPLACE TRIGGER recovery_operation_history BEFORE UPDATE OR DELETE ON recovery_operations
    FOR EACH ROW EXECUTE FUNCTION guard_recovery_history('operation');
CREATE OR REPLACE TRIGGER recovery_attempt_history BEFORE UPDATE OR DELETE ON recovery_attempts
    FOR EACH ROW EXECUTE FUNCTION guard_recovery_history('attempt');
