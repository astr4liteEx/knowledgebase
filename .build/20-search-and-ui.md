# 20 — Search, saved views and UI preferences

Status: todo
Depends on: 14, 15, 16
Owner: -

## Goal

Make large knowledge bases easier to navigate without changing the existing
query contract by surprise; add accessible saved preferences.

## Work

- [ ] Resolve [ADR 0018](../docs/adr/0018-search-and-ui-preferences.md).
      Add an explicit prefix/relevance mode with deterministic tie-breaking,
      escaped text snippets, filters and bounded pagination. Retain the old
      defaults for existing CLI/API clients.
- [ ] Search the relevant entry title, slug, summary, content, tags and key
      values. Align online and offline behaviour through shared search
      code; specify and test the FTS5-unavailable fallback and disclose
      differences if exact ranking parity is not feasible.
- [ ] Add type/tag facets and account-owned saved filter/sort views. Check
      authorization on all reads and writes; a saved view stores filters,
      not a snapshot of results. Do not expose another account's views.
- [ ] Add Auto/Dark/Light theme preference. Auto follows the OS; preserve
      existing saved dark/light values, no-JavaScript fallback and
      before-paint behaviour. Amend ADR 0013 only when implemented.
- [ ] Add documented, accessible keyboard navigation and a help view.
      Shortcuts must not fire while typing or interfere with assistive
      technology. Search suggestions in the header are optional polish,
      not a substitute for step 16's live updates.
- [ ] Update query/API/CLI contracts, cache/index migrations, schema
      versions if needed, UI checklist, accessibility and performance docs.

## Acceptance

- [ ] Old queries retain their documented results and ordering. New
      prefix/relevance tests include slug, exact key, Unicode, punctuation,
      injection-looking inputs and stable pagination.
- [ ] Online and synced offline searches have the documented semantics,
      including fallback without FTS5. Index rebuild after upgrade is
      interruption-safe; pending overlays and tombstones remain correct.
- [ ] Saved views are private to their owner and remain correct as entries
      change. XSS fixtures and authorized/unauthorized access are tested.
- [ ] Auto responds to OS preference changes; existing explicit dark/light
      settings remain unchanged. No-JavaScript pages work, and keyboard,
      reduced-motion and screen-reader checks are recorded.
- [ ] Benchmark and record latency, memory and index rebuild times with
      20,000 fixture entries; no unbounded fallback query or result list.
- [ ] `go test ./internal/search/... ./internal/store/... ./internal/cache/... ./internal/server/... ./internal/cli/...`
      and `scripts/check.sh` pass; relevant container CI is green.

## References

- `.design/11-client-cache-and-sync.md`, `.design/12-admin-ui.md`
- `.design/19-collaboration-and-assistance.md`
- `docs/adr/0013-admin-ui-follows-glance-look.md`
- `docs/adr/0018-search-and-ui-preferences.md`
