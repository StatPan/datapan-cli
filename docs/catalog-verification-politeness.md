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
  or without `Retry-After`. An explicit `data.go.kr` gateway quota code 22 or
  `LIMITED_NUMBER_OF_SERVICE_REQUESTS_EXCEEDS_ERROR` also stops the host on the
  first observation, including for `api.odcloud.kr`. JSON and XML gateway error
  envelopes can take precedence over successful fields, including explicit
  `OpenAPI_ServiceResponse.cmmMsgHeader` inside `response.body` or its `items`.
  Bare fields in data items do not signal a host stop. Other explicit gateway
  errors (such as code 30) fail only the affected row. Unrelated hosts keep
  their own counters and gates.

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
non-quota gateway error receives `data_go_kr_gateway_error`. A new operation
that cannot start within its own pacing budget is `skipped` with
`politeness_wait_timeout`. Rows affected by these reasons omit URLs, parameters
and provider text. Pre-existing skip and failure reasons still apply when an
operation does not attempt provider I/O.
