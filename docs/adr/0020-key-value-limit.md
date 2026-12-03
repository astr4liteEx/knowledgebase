# 0020 — Allow more key values per entry

Status: accepted (2026-12-03)

## Context

A reusable finding can cover hundreds or thousands of Nessus plugins, such as
plugins for outdated software. The original limit of 100 values per key
definition prevents such a finding from being represented as one entry.

## Decision

Raise the structural limit to 10,000 values per key definition on an entry.
The limit is shared by all key definitions rather than treating Nessus
specially. Each value remains limited to 200 characters, and the existing
change, request, record and other size limits still apply. Structural
validation remains mandatory, including under force.

## Alternatives and consequences

- A configurable limit would need to be distributed to clients for offline
  validation and reflected in schemas. A fixed higher limit avoids a new
  configuration contract while accommodating large findings.
- A Nessus-only exception would add scanner-specific behaviour to the generic
  correlation model.
- The higher ceiling increases the work and storage needed for entries with
  large key lists. Existing deployments need no data migration, but clients
  must be updated to propose entries over the previous limit.
- Lookup responses repeat an entry for each matching value. A sufficiently
  large batch can exceed the client's response size limit even when the entry
  is within the structural limit; the lookup format is unchanged.
