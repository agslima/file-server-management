Feature: Caller-bound create-folder authorization
  The File Engine makes the final authorization and tenant-membership decision.
  Laravel forwards the caller and returns the authoritative denial.
  This scenario runs only with the backend demo service credential disabled.

  Background:
    Given an isolated local Compose stack with two existing tenant namespaces
    And the synthetic acme and beta principals each belong only to their own tenant
    And a synthetic viewer belongs to acme but lacks write permission

  Scenario Outline: Cross-tenant write is denied even with a supplied requestedBy
    When the <actor> principal requests a folder in <target> through Laravel
    And supplies the target tenant's principal as requestedBy
    Then HTTP 403 returns AUTHZ_DENY with reason tenant_mapping_denied
    And the error identifies the target tenant and request correlation
    And the File Engine does not enqueue a task for the denied request
    And the requested directory is absent at the storage observation

    Examples:
      | actor | target |
      | acme  | beta   |
      | beta  | acme   |

  Scenario: Tenant membership alone does not grant write permission
    When the acme viewer requests a folder in acme through Laravel
    Then HTTP 403 returns AUTHZ_DENY with reason access_denied
    And the File Engine does not enqueue a task for the denied request
    And the requested directory is absent at the storage observation

  Scenario Outline: Missing or invalid authentication fails closed
    When a request with <credential> is submitted through Laravel
    Then HTTP 401 is returned
    And the requested directory is absent at the storage observation

    Examples:
      | credential |
      | missing    |
      | invalid    |

  Scenario Outline: The denial checks do not disable legitimate operations
    When the <actor> principal requests a folder in its own tenant through Laravel
    Then a task is returned and reaches success when polled with that caller
    And the directory exists in that tenant's local storage namespace

    Examples:
      | actor |
      | acme  |
      | beta  |
