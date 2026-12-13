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
- A bodyless GET or HEAD can retry one HTTP 429 through the same gate. Two
  consecutive HTTP 429 responses stop the host for the run. An explicit
  `data.go.kr` gateway quota error (including the `api.odcloud.kr` alias) (`returnReasonCode` 22 or
  `LIMITED_NUMBER_OF_SERVICE_REQUESTS_EXCEEDS_ERROR`) stops the host on the
  first observation, even when the response also contains successful fields.
  A stopped host gets no more requests, through any verification path. Other
  hosts keep their own counters and gates.

Live verification adds optional `politeness` evidence to the v1 report,
identical in `--json` output and the report saved with `--output`. It records
`host_count`, `attempts`, `skipped`, and a sorted `hosts` array (empty for an
untouched run). Each host records `host`, `attempts`, `http_429_responses`,
`skipped`, optional `min_start_spacing_ms` measured at client dispatch, and
optional normalized `retry_after` (latest valid delta or GMT HTTP-date), and
optional `stop_reason`: `sustained_http_429` or
`data_go_kr_quota_exhausted`. A host with fewer than two starts omits the
spacing measurement. Counts reflect dispatched requests, including retries
and dispatches that fail before receiving a response, not confirmed provider
receipt. The host evidence contains no paths, query values, provider body text
or credentials. It is intentionally not aggregated in merged reports.

The row that observes a stopping response is `failed`; later operations
blocked by that host's stop are `skipped` with the same fixed reason. An
isolated 429 that cannot be retried is `failed` with `http_429`. A new
operation that cannot start within its own pacing budget is `skipped` with
`politeness_wait_timeout`. Pacing-affected rows omit URLs, parameters and
provider text. Pre-existing skip and failure reasons still apply when an
operation does not attempt provider I/O.
