# Responses input admission

King validates the Responses `input` container locally before account selection,
user/account concurrency slots, billing reservations and upstream dispatch.
HTTP JSON and SSE requests share the same gate. Native WebSocket first frames
are checked before account selection; subsequent `response.create` frames are
checked before turn admission and upstream writes in both pool and passthrough
modes (including the HTTP bridge).

## Contract

- Strings and arrays of objects are accepted. Existing legacy `messages` and
  string `prompt` aliases retain their conversion behavior.
- Numbers, booleans, single objects, duplicate `input` fields and non-object
  array elements are rejected locally. Invalid native `input` cannot be hidden
  by a legacy alias.
- HTTP rejections return 400 with `error.type=invalid_request_error` and the
  offending field/index in the message. Native WS uses a policy-violation close
  (1008), consistent with existing ingress validation.
- Null or omitted input remains accepted for continuation and prompt-template
  requests. Codex outbound bodies convert these to an empty list; nonempty
  strings become one user message. Public API-key protocols keep their shape.
- The pooled WS path normalizes only the outbound copy, retaining original
  session payloads for history and continuation comparisons. Safe retries send
  the same normalized wire payload.
- Local input validation errors never count as account scheduling failures.
  Existing credential, rate-limit and server-failure handling is unchanged.

This is container validation, not a replacement for every upstream item schema.
Tool-call linkage, service tier, reasoning, compaction and other existing guards
still apply. Rejected requests do not call an upstream or create model usage.
No database migration or new runtime setting is needed.

## Verification

Tests use local fake HTTP/WS upstreams only:

```sh
cd backend
go test -tags unit ./internal/service ./internal/handler \
  -run 'Test(ValidateOpenAIResponsesInput|NormalizeOpenAIResponsesIngressInput|ResponsesInputGuard|CodexInputList)' -count=1
go test -race -tags unit ./internal/service ./internal/handler \
  -run 'Test(ResponsesInputGuard|CodexInputList_NativeWireEveryTurn|CodexInputList_HTTPToSmartWSWire)' -count=1
go test -tags unit ./internal/service -run '^$' \
  -bench '^BenchmarkResponsesInputGuard$' -benchmem -benchtime=300ms
```

On an Apple M2 Max with Go 1.27.4, the additional native-input guard measured
about 0.002 ms for 4 KiB, 0.028 ms for 64 KiB, 0.44 ms for 1 MiB and 20.2 ms
for 45 MiB. These fixtures allocated 0 heap bytes per check and retained the
original byte buffer. These are local microbenchmarks, not production latency
or full-request benchmarks. Cost scales with bytes/items; it does not involve
network I/O, database queries or complete payload decoding. Legacy conversion
and string-to-message conversion can allocate, as they did previously.

Production rollout must use the existing King blue/green release process.
