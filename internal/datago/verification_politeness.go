package datago

// VerificationPoliteness describes one live general catalog verification run.
// It is not a cross-run aggregate and is absent from merged and old reports.
type VerificationPoliteness struct {
	HostCount int                          `json:"host_count"`
	Attempts  int                          `json:"attempts"`
	Skipped   int                          `json:"skipped"`
	Hosts     []VerificationPolitenessHost `json:"hosts"`
}

type VerificationPolitenessHost struct {
	Host              string `json:"host"`
	Attempts          int    `json:"attempts"`
	HTTP429Responses  int    `json:"http_429_responses"`
	RetryAfter        string `json:"retry_after,omitempty"`
	Skipped           int    `json:"skipped"`
	MinStartSpacingMS *int64 `json:"min_start_spacing_ms,omitempty"`
	StopReason        string `json:"stop_reason,omitempty"`
}
