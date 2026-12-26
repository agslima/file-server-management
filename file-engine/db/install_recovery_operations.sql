-- Production psql entry point after 0005. See ADR 0010 for role setup.
-- Keep this outside migrations/ so cmd/migrate never executes psql commands.
\set ON_ERROR_STOP on
BEGIN;
SET LOCAL search_path TO :"recovery_schema", pg_temp;
SELECT current_schema() = :'recovery_schema' AND EXISTS (
    SELECT FROM pg_catalog.pg_roles r
    WHERE rolname = :'guard_role' AND NOT rolcanlogin AND NOT rolsuper
      AND NOT rolcreaterole AND NOT rolcreatedb AND NOT rolreplication
      AND NOT rolbypassrls
      AND NOT has_schema_privilege(r.oid, current_schema(), 'CREATE')
      AND NOT EXISTS (SELECT FROM pg_catalog.pg_auth_members WHERE member = r.oid)
) AS valid_target \gset
\if :valid_target
\ir migrations/0006_recovery_operations.sql
GRANT USAGE, CREATE ON SCHEMA :"recovery_schema" TO :"guard_role";
GRANT SELECT (version_id, owns_version) ON recovery_operations TO :"guard_role";
ALTER FUNCTION reject_owned_resolution() OWNER TO :"guard_role";
REVOKE CREATE ON SCHEMA :"recovery_schema" FROM :"guard_role";
COMMIT;
\else
ROLLBACK;
DO $$ BEGIN RAISE EXCEPTION 'invalid recovery schema or guard owner'; END $$;
\endif
