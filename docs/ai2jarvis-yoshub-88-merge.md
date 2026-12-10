# King merge: v0.2.28-yoshub.88

Date: 2026-12-10 (Asia/Shanghai).

This is a source merge and local verification, not a production release.

## Sources

- Deployed custom baseline: `6e15d8a28a7f33afb3db104012fb5c4d5b63883c`.
- Upstream release: [v0.2.28-yoshub.88](https://github.com/HDWWWW/yoshub-sub2api/releases/tag/v0.2.28-yoshub.88).
- Upstream commit: `1ee3ae4e53de5816ee31a6560ad1a3aa30e2bb44`.
- Integration branch: `codex/merge-king-yoshub-88`.

The release was rechecked against GitHub on the merge date. Upstream changes
include the official 0.2.28 gateway updates, dynamic Muze/Fendudu catalogs,
independent backup plans, current-rotation replacement purchases, IPv6 rotation,
upstream service-tier reporting, and separate accounting for operator probes.

## Conflict decisions

1. Keep our 1208 catalog-driven plans in manual purchases, automatic rules,
   rotation, daily schedules, and the new backup selector. Preserve opaque plan
   IDs such as `business-v3.2027` and their concurrency/quota overrides. A missing
   or disabled quote cannot authorize a new purchase, including a forced manual
   purchase. Existing idempotent receipts remain queryable/retryable.
2. Combine that contract with upstream dynamic Muze/Fendudu products. Muze's exact
   SKU takes precedence over a historical tier when the durable matching order
   is available. Keep Muze tier inheritance and the 558669 adapter's fixed plan
   mapping. Shared setting maps reject reserved keys and credential-like values.
3. Adopt upstream replacement routing: newly needed automatic purchases use the
   current route/configuration. Existing accepted tasks retain their identities;
   failed manual/daily tasks do not silently become replacement purchases.
4. Keep early Responses input validation before account selection and preserve
   the upstream JSON-validation marker. Strings, objects, arrays, null, and legacy
   ingress aliases retain their protocol-specific compatibility. Only the
   outbound Codex copy becomes a list. Native WS initial writes and safe retries
   use the same normalized copy, without altering stored client context.
5. Keep upstream bridge-history error handling alongside our local input-error
   classification. Neither is charged to account health. Preserve the existing
   SmartWS environment limits, bounded cold/warm waits, diagnostics, and identity
   isolation while accepting upstream transport and retry changes.
6. Use the upstream versions of fixes it has already incorporated: request errors
   do not cause account health penalties, OAuth temporary pauses stay disabled,
   fallback is prepared before risk stops, and OpenAI OAuth creation defaults
   remain available. Do not restore older implementations over those updates.

Some upstream tests assumed 1208 only accepted `pro5x`/`pro20x`. Those assertions
now use 558669 to check the fixed-plan boundary. 1208 still checks the current
catalog, availability, price, and budget before ordering. UI tests for valid
manual purchases now supply actual catalog quotes instead of an empty catalog.

## Verification

All supplier and model interactions in the checks use local fixtures. No paid
orders, production database updates, release tags, or traffic switches were made.

| Check | Result |
| --- | --- |
| Locked frontend install with pnpm 9.15.9 | Passed offline |
| Full frontend suite | 432 files, 3811 tests passed |
| Final refill UI regression | 144 tests passed |
| Frontend typecheck, lint and production build | Passed |
| `go test -tags=unit -p=4 ./...` | Passed, 66 packages with tests |
| `go test -tags=integration -p=2 ./... -timeout=10m` | Passed, 60 packages with tests |
| PostgreSQL/Redis migration and lifecycle regression | Passed |
| SmartWS, request-error, input, refill and fallback race checks | Passed |
| Embedded frontend server, macOS arm64 and Linux amd64 | Built successfully |
| Compose gateway settings, security, resources, simple mode and Caddy SSE/cache checks | Passed |

The final UI change (retaining an incompatible selected plan as a disabled option)
was followed by the refill regression, lint, typecheck and rebuild. Vite still
reports its existing large-chunk advisory; it does not fail the build.

The PostgreSQL checks apply migrations in isolated containers, verify repeat and
concurrent migration startup, account/proxy rotation, probe usage isolation,
upstream service-tier persistence, and scheduling projections. Added SQL files
are unchanged from the upstream tag; existing SQL migration checksums are kept.

## Deployment boundary

Deploy this merge only through the established King blue/green process. Preserve
the live provider credentials, saved 1208 plan and price limits, SmartWS runtime
environment, shared concurrency state, and refill worker ownership. Rehearse the
database upgrade with a backup, warm the inactive instance, switch new traffic,
then drain the previous instance. Source tests are not production acceptance.
