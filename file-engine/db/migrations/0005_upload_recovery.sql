-- Replayed by cmd/migrate. Refuse unrelated pre-existing tables instead of
-- silently accepting them via CREATE TABLE IF NOT EXISTS.
DO $migration$
DECLARE
    versions_table CONSTANT REGCLASS := to_regclass('upload_versions');
    dlq_table CONSTANT REGCLASS := to_regclass('scan_dlq_entries');
BEGIN
    IF versions_table IS NOT NULL OR dlq_table IS NOT NULL THEN
        IF obj_description(versions_table, 'pg_class') IS DISTINCT FROM 'fsm.upload_versions.0005'
           OR obj_description(dlq_table, 'pg_class') IS DISTINCT FROM 'fsm.scan_dlq_entries.0005' THEN
            RAISE EXCEPTION 'unexpected or incomplete upload recovery schema';
        END IF;
        RETURN;
    END IF;

    CREATE TABLE upload_versions (
        version_id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
        tenant_id TEXT NOT NULL REFERENCES tenants(id) ON DELETE RESTRICT,
        operation_id TEXT NOT NULL CHECK (btrim(operation_id) <> ''),
        actor_id TEXT NOT NULL CHECK (btrim(actor_id) <> ''),
        destination TEXT NOT NULL,
        storage_namespace TEXT NOT NULL CHECK (btrim(storage_namespace) <> ''),
        stage_path TEXT GENERATED ALWAYS AS ('/quarantine/' || tenant_id || '/' || version_id::text) STORED,
        policy_revision TEXT NOT NULL CHECK (btrim(policy_revision) <> ''),
        created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
        size_bytes BIGINT CHECK (size_bytes >= 0),
        sha256 TEXT CHECK (sha256 ~ '^[0-9a-f]{64}$'),
        sealed_at TIMESTAMPTZ,
        CONSTRAINT upload_scope UNIQUE (tenant_id, version_id, sha256),
        CONSTRAINT upload_operation UNIQUE (tenant_id, operation_id),
        CONSTRAINT upload_stage UNIQUE (storage_namespace, stage_path),
        CONSTRAINT upload_identity CHECK (
            num_nonnulls(size_bytes, sha256, sealed_at) IN (0, 3)
        ),
        CONSTRAINT upload_target CHECK (
            tenant_id <> '' AND tenant_id !~ '[/[:cntrl:]]' AND tenant_id NOT IN ('.', '..')
            AND starts_with(destination, '/tenants/' || tenant_id || '/')
            AND destination !~ '(^|/)[.]{1,2}(/|$)|//|/$|[[:cntrl:]]'
            AND strpos(destination, chr(92)) = 0
        )
    );

    -- Presence of this row is the scanner-error quarantine decision. Resolution
    -- closes the retry only. It cannot release an object from quarantine.
    CREATE TABLE scan_dlq_entries (
        id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
        tenant_id TEXT NOT NULL,
        version_id UUID NOT NULL UNIQUE,
        sha256 TEXT NOT NULL,
        attempts INTEGER NOT NULL CHECK (attempts > 0),
        error_code TEXT NOT NULL CHECK (error_code IN ('timeout', 'unavailable', 'protocol', 'scanner_error')),
        created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
        resolved_at TIMESTAMPTZ,
        resolved_by TEXT CHECK (btrim(resolved_by) <> ''),
        CONSTRAINT dlq_sealed_version FOREIGN KEY (tenant_id, version_id, sha256)
            REFERENCES upload_versions(tenant_id, version_id, sha256) ON DELETE RESTRICT,
        CONSTRAINT dlq_resolution CHECK ((resolved_at IS NULL) = (resolved_by IS NULL))
    );
    CREATE INDEX scan_dlq_open ON scan_dlq_entries (tenant_id, created_at, id) WHERE resolved_at IS NULL;
    COMMENT ON TABLE upload_versions IS 'fsm.upload_versions.0005';
    COMMENT ON TABLE scan_dlq_entries IS 'fsm.scan_dlq_entries.0005';
END
$migration$;

-- The only permitted updates are first seal and first manual resolution.
CREATE OR REPLACE FUNCTION guard_upload_recovery() RETURNS trigger
LANGUAGE plpgsql AS $guard$
BEGIN
    IF TG_OP = 'UPDATE' THEN
        IF TG_ARGV[0] = 'seal' THEN
            IF OLD.sealed_at IS NULL AND NEW.sealed_at IS NOT NULL
               AND ROW(OLD.version_id, OLD.tenant_id, OLD.operation_id, OLD.actor_id, OLD.destination,
                       OLD.storage_namespace, OLD.policy_revision, OLD.created_at)
                 IS NOT DISTINCT FROM
                   ROW(NEW.version_id, NEW.tenant_id, NEW.operation_id, NEW.actor_id, NEW.destination,
                       NEW.storage_namespace, NEW.policy_revision, NEW.created_at) THEN
                RETURN NEW;
            END IF;
        ELSIF TG_ARGV[0] = 'resolve' THEN
            IF OLD.resolved_at IS NULL AND NEW.resolved_at IS NOT NULL
               AND ROW(OLD.id, OLD.tenant_id, OLD.version_id, OLD.sha256, OLD.attempts, OLD.error_code, OLD.created_at)
                 IS NOT DISTINCT FROM
                   ROW(NEW.id, NEW.tenant_id, NEW.version_id, NEW.sha256, NEW.attempts, NEW.error_code, NEW.created_at) THEN
                RETURN NEW;
            END IF;
        END IF;
    END IF;
    RAISE check_violation USING MESSAGE = 'invalid upload recovery transition';
END
$guard$;

CREATE OR REPLACE TRIGGER upload_version_immutable BEFORE UPDATE OR DELETE ON upload_versions
    FOR EACH ROW EXECUTE FUNCTION guard_upload_recovery('seal');
CREATE OR REPLACE TRIGGER scan_dlq_immutable BEFORE UPDATE OR DELETE ON scan_dlq_entries
    FOR EACH ROW EXECUTE FUNCTION guard_upload_recovery('resolve');

-- Keep the primary event in the statement transaction, including when the
-- client disconnects. No event is emitted for an idempotent no-op.
CREATE OR REPLACE FUNCTION audit_upload_recovery() RETURNS trigger
LANGUAGE plpgsql AS $audit$
DECLARE
    is_insert CONSTANT BOOLEAN := TG_OP = 'INSERT';
    v upload_versions%ROWTYPE;
    event_name TEXT;
    principal TEXT;
    details JSONB := '{}'::jsonb;
BEGIN
    IF TG_TABLE_NAME = 'upload_versions' THEN
        v := NEW;
        IF is_insert AND v.sealed_at IS NOT NULL THEN
            RAISE check_violation USING MESSAGE = 'upload intent must precede sealing';
        END IF;
        event_name := CASE WHEN is_insert THEN 'upload.intent' ELSE 'upload.sealed' END;
        principal := v.actor_id;
    ELSE
        IF is_insert AND NEW.resolved_at IS NOT NULL THEN
            RAISE check_violation USING MESSAGE = 'new scan failure must be unresolved';
        END IF;
        SELECT * INTO STRICT v FROM upload_versions
            WHERE tenant_id = NEW.tenant_id AND version_id = NEW.version_id AND sha256 = NEW.sha256;
        event_name := CASE WHEN is_insert THEN 'upload.quarantined' ELSE 'upload.dlq_resolved' END;
        principal := coalesce(NEW.resolved_by, v.actor_id);
        details := jsonb_build_object('dlq_id', 'scan-dlq-' || NEW.id::text,
            'attempts', NEW.attempts, 'error_code', NEW.error_code);
    END IF;
    INSERT INTO audit_events(event_type, correlation_id, metadata)
    VALUES (event_name, v.operation_id, details || jsonb_build_object(
        'actor_id', principal, 'tenant_id', v.tenant_id, 'version_id', v.version_id,
        'destination', v.destination, 'policy_revision', v.policy_revision));
    RETURN NEW;
END
$audit$;

CREATE OR REPLACE TRIGGER upload_version_audit AFTER INSERT OR UPDATE ON upload_versions
    FOR EACH ROW EXECUTE FUNCTION audit_upload_recovery();
CREATE OR REPLACE TRIGGER scan_dlq_audit AFTER INSERT OR UPDATE ON scan_dlq_entries
    FOR EACH ROW EXECUTE FUNCTION audit_upload_recovery();
