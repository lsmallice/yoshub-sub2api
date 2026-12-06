# OpenAI OAuth account form defaults

New OpenAI OAuth accounts start with concurrency 150 and WS `ctx_pool`.
The IPv6 primary pool is selected when its status is configured and enabled.
It is only a saved allocation choice; opening the form does not allocate an IP.
Failed status reads retain the existing selection. Late asynchronous reads do
not replace an explicit direct or specified proxy selection. Switching to an
API-key or another platform removes only an automatically applied proxy choice;
manual proxy choices remain. API-key WS keeps its existing disabled default.

Priority 1, Codex OAuth profile, privacy enabled and load factor inherited from
concurrency already match the requested form. Existing accounts are not batch
modified. Explicit import/update operations retain their normal update behavior.

Form tests cover enabled/disabled IPv6 pools, delayed status responses, dialog
close/reopen, and the other platform and API-key defaults. Type checking and
the production frontend build must pass before release.
