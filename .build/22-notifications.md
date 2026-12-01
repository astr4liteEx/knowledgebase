# 22 — Account notifications

Status: todo
Depends on: 14, 15, 16, 19
Owner: -

## Goal

Show people durable, account-specific notices when a change they are
involved in is reviewed or needs revision.

## Work

- [ ] Add bounded, retained in-app notifications for approval, rejection and
      requested revisions. Define recipients, deduplication, unread/read
      state, retention, deletion and behavior for disabled accounts.
- [ ] Create notifications with the associated decision transaction or a
      transactionally reliable mechanism. Use the live stream only to
      invalidate the notification view; it is not durable delivery.
- [ ] Add an account-specific UI and authorized list/read actions. Respect
      current access when following links; do not reveal another account's
      notices or admin-only check/audit content.
- [ ] Document backup/restore, privacy, limits and retention. Do not add
      email, external push or webhooks in this step.

## Acceptance

- [ ] Review outcomes create one notice per intended recipient, not for
      unrelated users; retry and concurrent decision tests do not duplicate
      or lose notices. Rollback creates none.
- [ ] Notices survive reconnect and restart; a missed stream hint is
      recovered by reading current notifications. Authorization and
      account disable are tested on every route.
- [ ] Read/unread operations, pagination and retention are bounded and
      tested; current review and audit semantics do not change.
- [ ] `go test ./internal/store/... ./internal/server/...` and
      `scripts/check.sh` pass; relevant container CI is green.

## References

- `.design/07-review-pipeline.md`, `.design/14-security.md`
- `.design/19-collaboration-and-assistance.md`
