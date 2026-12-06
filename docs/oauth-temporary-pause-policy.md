# OAuth temporary pause policy

Accounts with `type=oauth` do not enter the temporary-unschedulable state.
This applies to custom error rules (account and model scope), refreshable 401,
pre-threshold 403, transport failures, stream-timeout temporary actions, token
refresh retry exhaustion and temporary credential-probe actions. Generic and
conditional repository writers refuse OAuth temporary-state updates. The form
does not offer temporary rules for OAuth accounts.

The scheduler ignores legacy OAuth temporary-state snapshots and legacy
model-scoped custom temporary rules. API-key accounts retain temporary rules.
Manual scheduling switches, lease expiry, permanent credential failures, provider
quota windows and explicit persistent stop policies remain separate. A successful
token refresh still clears legacy state and invalidates existing caches.

No extra database lookup is added to successful model requests. The account-type
guard runs before temporary mutation, notification and runtime blocking. Explicit
quota and permission checks still apply; disabled temporary quarantine may cause
future requests to try a temporarily failing account again. Existing per-request
retry and uncertain-dispatch no-replay boundaries are unchanged.

For blue/green rollout, retain old-process drain and single refill ownership.
After the old process exits, clear only OAuth temporary columns and corresponding
temporary-state cache entries; publish scheduler invalidations. Do not use the
broad recover-state endpoint, which also clears provider quota/model limits.
No migration or persistent setting change is required.
