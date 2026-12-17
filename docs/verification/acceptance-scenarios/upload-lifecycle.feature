@acceptance @CL-047 @INV-LIFECYCLE @INV-MUTATION
Feature: Scan-gated resumable upload through the Laravel control plane
  An API caller submits an upload through Laravel. The integration environment
  supplies a File Engine principal authorized for the fixture tenant "acme".
  The File Engine owns the final scan and publication decision.

  Background:
    Given the backend, File Engine, worker, Redis, and PostgreSQL are ready
    And the upload policy requires a clean malware scan
    And the configured integration principal is authorized for tenant "acme"

  Scenario: A clean upload is published after scanning
    Given the caller has a new upload target "/tenants/acme/docs/report.txt"
    When the caller initiates the upload through the backend
    And the caller uploads the content "hello-clean" at offset 0
    And the caller completes the upload
    Then initiation returns HTTP 200 with an upload identifier
    And the chunk request returns HTTP 202
    And completion returns HTTP 200 with scan_status "clean"
    And the final object contains the uploaded bytes
    And the staging object is no longer present

  Scenario: An infected upload is denied publication
    Given the caller has a new upload target "/tenants/acme/docs/eicar.txt"
    When the caller initiates the upload through the backend
    And the caller uploads the infected test fixture at offset 0
    And the caller completes the upload
    Then initiation returns HTTP 200 with an upload identifier
    And the chunk request returns HTTP 202
    And completion returns HTTP 403 with code "UPLOAD_ERROR" and reason "complete_failed" or "upload_failed"
    And the error is non-retryable and identifies tenant "acme" and request "req-upload-dirty-1"
    And the final object is not published
    And the staged content remains quarantined

  Scenario: Repeating completion with the same idempotency key is deterministic
    Given the caller has completed a clean upload
    When the caller repeats completion with the same upload identifier and idempotency key
    And the request uses the same correlation identifier
    Then the replay returns HTTP 200
    And the replay response body equals the original completion response
