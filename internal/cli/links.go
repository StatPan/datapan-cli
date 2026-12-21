package cli

import (
	"net/url"
	"strings"
)

const (
	canonicalInstallURL  = "https://datapan.statpan.com/install"
	canonicalPricingURL  = "https://datapan.statpan.com/pricing"
	canonicalWaitlistURL = "https://datapan.statpan.com/waitlist"
	canonicalDatasetsURL = "https://datapan.statpan.com/datasets"
	canonicalStatusURL   = "https://status.statpan.com/datapan"

	canonicalUTMSource   = "datapan_cli"
	canonicalUTMCampaign = "oss_quickstart"
)

func canonicalLink(baseURL, medium, content string) string {
	switch medium {
	case "cli", "docs", "error":
	default:
		medium = "cli"
	}
	var b strings.Builder
	b.WriteString(baseURL)
	b.WriteString("?utm_source=")
	b.WriteString(url.QueryEscape(canonicalUTMSource))
	b.WriteString("&utm_medium=")
	b.WriteString(url.QueryEscape(medium))
	b.WriteString("&utm_campaign=")
	b.WriteString(url.QueryEscape(canonicalUTMCampaign))
	if trimmed := strings.TrimSpace(content); trimmed != "" {
		b.WriteString("&utm_content=")
		b.WriteString(url.QueryEscape(trimmed))
	}
	return b.String()
}

func canonicalInstallLink(medium, content string) string {
	return canonicalLink(canonicalInstallURL, medium, content)
}

func canonicalPricingLink(medium, content string) string {
	return canonicalLink(canonicalPricingURL, medium, content)
}

func canonicalWaitlistLink(medium, content string) string {
	return canonicalLink(canonicalWaitlistURL, medium, content)
}

func canonicalDatasetLink(publicDatasetID, medium, content string) string {
	trimmed := strings.TrimSpace(publicDatasetID)
	if trimmed == "" {
		return canonicalLink(canonicalDatasetsURL, medium, content)
	}
	return canonicalLink(canonicalDatasetsURL+"/"+url.PathEscape(trimmed), medium, content)
}

func canonicalStatusLink(medium, content string) string {
	return canonicalLink(canonicalStatusURL, medium, content)
}

func helpTopicSlug(topic string) string {
	var b strings.Builder
	prevUnderscore := false
	for _, r := range strings.ToLower(strings.TrimSpace(topic)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevUnderscore = false
		} else if !prevUnderscore && b.Len() > 0 {
			b.WriteByte('_')
			prevUnderscore = true
		}
	}
	return strings.TrimRight(b.String(), "_")
}
