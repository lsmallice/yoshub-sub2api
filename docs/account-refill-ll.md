# LL customer API refill

LL is a separate supplier in King account refill. The adapter targets the customer API described by `customer-api.md`, version `20261103-customer-orders1` and its payment-source update. No upstream purchase is made when reading the account page, saving the connection, or refreshing products.

## Configure

1. Open Accounts > LL refill and choose the group.
2. The default marketplace is `https://shop.laoliimage2.win/api/customer/v1`. Enter a customer `mk_` key and the payment source. A custom HTTPS origin (or complete `/api/customer/v1` base) is also accepted. The default is only displayed for an unconfigured connection; it does not replace a saved address or configure purchasing. The key needs `read`, `orders:write`, and `download`. King does not use the marketplace Sub2 management key, push profiles, or remote replenishment plans.
3. Verify and save. A blank key preserves the existing key for the same marketplace. Changing the marketplace requires a newly entered key. Unresolved orders and active credential synchronization prevent replacing the connection.
4. Set the LL maximum unit price and daily budget in the rules tab. The UI uses CNY; persistence and purchase payloads use integer cents. Both limits start at zero, so saving a connection never implicitly authorizes a purchase.
5. Select a product from the customer catalog. Manual refill buys one account. LL can also be the primary supplier, a rotation step, or an explicitly selected backup with its own product. Existing daily schedules, demand checks, counts, timeout handling and saved account settings apply.

Products are loaded with pagination, at most 2,000 entries per refresh. Unlisted selected IDs remain visible, and a missing or unavailable product cannot be purchased. Saving rules does not substitute a similarly named plan. Refresh failure retains the previous successful snapshot and reports an error.

## Purchase and money

The local task, selected price, product, delivery settings, funding source and complete request are durable before `POST /orders`. Every purchase has quantity 1, delivery choice `download`, and `allow_reservation=false`. An explicitly selected reserve-mode product still follows the supplier's documented seller-fulfillment behavior. King does not create `/plans` or `/group-supply` rules at the marketplace.

The idempotency key is `king-refill-<local task UUID>`. Network failures, incomplete responses, rate limits and 5xx responses retry this exact key and body. A successful receipt must match the product, quantity, amount and delivery choice before it is used. No manual order number entry is needed for ordinary response-loss recovery.

Documented atomic purchase rejections (`INSUFFICIENT_BALANCE`, `PRICE_CHANGED_CONFIRM`, `OUT_OF_STOCK`, or invalid order fields with their corresponding HTTP status) end the task and release the local reservation. Unknown conflicts, removed orders, auth errors and supplier delivery/login failures do not prove a refund. They retain the original task and budget. Manual orders never automatically create replacement purchases.

LL money is separate from 1208/558669 points and prepaid supplier units. All suppliers still share the rule's daily order-count limit. LL `auto` funding does not combine personal and shared funds in one order. Batch reservations conservatively require one funding source to cover the batch.

The document does not expose a stable actual-payer wallet identity. Pending unconfirmed holds are therefore conservatively combined across rules on the same marketplace, including different keys; this is not independent per-customer wallet accounting. Daily CNY budgets remain per group, matching the existing rule model. Supplier wallet reads and its atomic debit remain authoritative.

## Delivery and expiry

`completed` means the product was delivered; it does not mean the account file is ready. King waits for `account_status.can_download_json`, downloads Sub2 JSON, then verifies the order and generation again. The first download can start the supplier's rental clock. King reads the resulting fixed expiry instead of creating a fresh 100-minute deadline.

Only a valid one-account OpenAI OAuth Sub2 document is imported. Fixed source leases take priority. When the original order explicitly confirms `timing.limited_account=false` and no fixed deadline, King accepts its already-started receipt countdown: `receipt_source` must identify a download/import, and `timing.receipt.estimated_until` must agree with the receipt start and snapshotted validity minutes. This timestamp is frozen as a supplier estimate, not a confirmed lease; retries and credential generations cannot extend it. The saved local fixed/health-duration/retention policy still applies. Missing flags, unstarted or inconsistent receipts remain blocked. Neither the supply timer nor OAuth token expiry is used as a receipt deadline, and no new duration is added from retry/import time.

King applies the task's saved groups, proxy/IPv6 mode, WS mode, concurrency, priority, multiplier, request compression, fingerprints and expiry policy. Supplier-provided local settings are ignored. A crash after creating the account recovers through `refill_job_id` without buying or creating another account.

For imported accounts with a known unexpired supplier lease or receipt estimate, King checks the original order every five minutes. A higher generation updates only validated credentials on the same account under a transaction, preserving groups, proxy, manual status and deadline. The original email and account identity must match. King does not request supplier relogin automatically. Download export is available after the initial local import; existing administrator step-up authorization applies.

## Rate limits and deployment

Pending orders normally use the existing response-based polling interval (about 20 seconds). Requests reserve a shared per-key allowance before HTTP: at most 50 requests per UTC minute across group rules, leaving space under the documented 60/minute limit. The count is stored under the existing shared advisory lock and survives process handoff; `Retry-After` and auth backoff also apply. This module does not run on the gateway request path.

Connection keys are encrypted and omitted from views and audit bodies. Configured URLs must use HTTPS without embedded credentials, query parameters or fragments. The HTTP client blocks redirects and uses the existing public-IP validated dialer. Response sizes are bounded and error messages never relay arbitrary supplier bodies.

No schema migration is required: optional LL state is stored in the existing refill settings. Blue/green releases must pause refill writes in the candidate slot using `SUB2API_REFILL_PAUSE_FILE`, drain the old worker, then hand off. Do not let an old binary rewrite settings containing LL tasks; rollback requires preserving these tasks and pausing old refill writers, not restoring stale budget/order data.

## Validation scope

Local contract and lifecycle tests use mocked HTTP responses, not real money or supplier accounts. They cover durable requests, exact retry payloads, rejected versus unknown outcomes, delayed JSON, fixed leases, import crash recovery, versioned credentials, budget isolation, cross-group holds, shared request limits, restricted administrator access and credential-free audit records. Frontend tests cover dynamic products, CNY/cents conversion, secret clearing and preserving pending requests/drafts.

On 2026-12-11, the public [customer API documentation](https://shop.laoliimage2.win/market/static/customer-api.md) matched the supplied file exactly. An unauthenticated `GET /api/customer/v1/products` returned HTTP 401 with `CUSTOMER_API_AUTH_REQUIRED`, confirming the route and authentication error format only.

The documentation has no complete product/order-detail response examples. The adapter supports catalog `items` or `products` arrays with optional total, and the documented top-level order fields with nested `account_status` and `timing`. On 2026-12-11, investigation of an operator-created original order confirmed a valid single-account OAuth delivery with `limited_account=false`, no fixed deadline and a 120-minute receipt estimate. This case is covered by import/recovery tests. No new purchase was created for that investigation. Unsupported or incomplete responses stop progress rather than guessing a purchase or importing the wrong account.
