# Reflected cross-site scripting

User input is reflected without escaping.

## Severity

high

## Description

A reflected cross-site scripting issue in the search form.

## Remediation

Encode output for the correct context.

## Proof of concept

Send `?q=<script>alert(1)</script>`.

## References

- https://example.test/advisory

## CVSS

7.5

## Related

- SMB signing not required (smb-signing-disabled)
