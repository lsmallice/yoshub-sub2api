# Request error contract with the main gateway

Upstream PR baseline: `v0.2.27-yoshub.82`, commit
`4fae9b9b2` on `yoshub/production`. This ports the request-error changes from
the separately deployed `0.2.26-yoshub.69-ai2jarvis.5` branch, preserving the
newer upstream concurrent-request normalization and requested service tiers.
This patch does not change WS connection timeouts, pool limits or reconnect policy.

Known request-validation failures retain HTTP/semantic status 400 and
`invalid_request_error`. The classifier reads provider error fields only.
It excludes explicit authentication, account access, billing/quota, model
availability, safety-policy and temporary capacity failures. The narrow legacy-message cases
cover the observed image format, image size, file download and context errors.

The outgoing HTTP/SSE/WS error retains its type, code and parameter, adding
missing semantic status. Existing IDs, terminal usage and service tier remain
present, and existing output redaction is retained. Standard fields do not grant
permission to emit arbitrary upstream diagnostics, headers or credentials.

These request failures do not retry the same unchanged request or select another
account. They bypass scheduler failure scores, API-key health failure counters
and custom request-error pause rules. Account authentication, rate limits,
capacity failures and explicit protocol repair attempts keep their existing
policies. Partial usage is retained for the existing billing owner.

For ordinary HTTP streaming Responses, an explicit encrypted-reasoning rejection
before output, tool activity or usage may remove reasoning ciphertext and retry
once on the same account. Readable history and other ciphertext are preserved.
Native WS, passthrough, background and previous-response continuations are excluded.
The retry clears the rejected attempt's error classification; its own final
response determines whether the result is a request error or an upstream failure.

## Validation

`TestRequestErrorContract*` covers classification, no retry, no account-health
penalty, HTTP/SSE conversion, actual SmartWS wire output and custom pause rules
on HTTP, stream events and WS handshakes. Native WS tests cover both context-pool
and passthrough modes, including per-turn health classification: a later server
failure must not inherit an earlier request error's health exemption.
The paired main-gateway test consumes the bytes exported by the King test:

```sh
KING_REQUEST_ERROR_WIRE_EXPORT=/tmp/king-request-error-wire.json \
  go test -tags unit ./internal/service -run '^TestRequestErrorContractSmartWSWire$' -count=1
```

There are 16 exported responses: eight HTTP 400 JSON responses and eight SSE
responses with partial output followed by one failed terminal. The main-gateway
checkout runs `TestRequestErrorContractRealKingWire` with the same environment
variable. No live models, user credentials or paid calls are used.

No migrations or online configuration changes are required. Release King and
the corresponding main-gateway fix using their existing blue/green controllers;
do not use the abandoned beta branch.
