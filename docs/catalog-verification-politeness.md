# General catalog verification: provider request pacing

`datapan catalog verify` (also available as `datapan verify` without `--health`)
paces gateway, adapter, and opted-in `--probe-unadapted` requests by default.
There is no opt-out. This is a per-invocation limit, not a cross-process or
cross-run rate limiter. Health receipts and other CLI commands retain their
own contracts.

- Hostnames are grouped case-insensitively, without a port or trailing dot.
  The minimum spacing is one second between starts. The client waits at least
  one second after receiving the response headers (or examining the bounded
  gateway error envelope), so connection setup cannot make starts too close.
- Requests do not follow redirects. The standard client disables connection
  reuse and HTTP/2 so transport-level retries cannot replay a provider request.
- A valid `Retry-After` delta or HTTP-date can extend the next start for that
  host. The operation timeout includes pacing. If pacing would exceed that
  timeout, the client does not issue the request early.
- The first HTTP 429 stops that host for the run. No method is retried, with
  or without `Retry-After`. On `data.go.kr` gateways (including `api.odcloud.kr`),
  body codes 22, 23 and 429 and explicit quota wording in recognized status fields
  also stop the host. Numeric and text forms such as `22`, `22.0` and `2.2e1`
  are compared exactly; nearby values are not rounded into a quota code. Body
  quota signals take precedence over all other status fields, but an HTTP 429
  always has stop reason `http_429`.
- The gateway examines recognized JSON/XML status envelopes, including named
  `OpenAPI_ServiceResponse.cmmMsgHeader` entries in `response.body` or its
  `items`, and attributes on recognized XML headers. Bare item fields do not
  count. Duplicate codes (even equal), mixed or malformed codes, or missing
  required codes fail the row without stopping the host. Each recognized header
  or service envelope must provide its own status; success in a sibling does
  not satisfy that requirement. A top-level gateway message requires its own
  code, and explicit error wording cannot be masked by a success code. Single
  consistent codes retain endpoint-specific response classification. Ordinary
  data without a status envelope is not treated as a malformed envelope.
  Unrelated hosts keep their own counters and gates.

Live verification adds optional `politeness` evidence to the v1 report,
identical in `--json` output and the report saved with `--output`. It records
`host_count`, `attempts`, `skipped`, and a sorted `hosts` array (empty for an
untouched run). Each host records `host`, `attempts`, `http_429_responses` (0 or
1), `skipped`, optional `min_start_spacing_ms` measured at client dispatch,
optional normalized `retry_after` (latest valid delta or GMT HTTP-date), and
optional `stop_reason`: `http_429` or `data_go_kr_quota_exhausted`. A host with
fewer than two starts omits the spacing measurement. Counts reflect dispatched
requests, including dispatches that fail before receiving a response, not
confirmed provider receipt. The host evidence contains no paths, query values,
provider body text or credentials. It is intentionally not aggregated in
merged reports.

The row that observes a stopping response is `failed`; later requests blocked
by that host's stop are `skipped` with the same fixed reason. A row with a
non-quota gateway error receives `data_go_kr_gateway_error` when detected by
the gateway gate. A row with ambiguous status receives `ambiguous_result_code`.
A new operation
that cannot start within its own pacing budget is `skipped` with
`politeness_wait_timeout`. Rows affected by these reasons omit URLs, parameters
and provider text. Pre-existing skip and failure reasons still apply when an
operation does not attempt provider I/O.
