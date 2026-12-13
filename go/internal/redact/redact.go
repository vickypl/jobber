package redact

import (
	"regexp"
	"strings"
)

var (
	otpContextRe   = regexp.MustCompile(`(?i)\b(otp|code|passcode|pin|verification[\s_-]*code)\b([^\d\n]{0,25})(\d{4,8})\b`)
	bearerRe       = regexp.MustCompile(`(?i)(Bearer\s+)[A-Za-z0-9._~+/=-]+`)
	secretKVRe     = regexp.MustCompile(`(?i)(password|secret|token|api_key|apikey|authorization|cookie)(["']?\s*[:=]\s*["']?)([^"'\s,&]+)`)
)

// Text scrubs OTPs, passwords, API keys, and bearer tokens from any string before logging or saving traces.
// Enforces Section 1.2 ("OTPs and passwords never logged") and Section 13.
func Text(input string) string {
	if input == "" {
		return ""
	}
	out := otpContextRe.ReplaceAllString(input, "${1}${2}[REDACTED_OTP]")
	out = bearerRe.ReplaceAllString(out, "${1}[REDACTED_TOKEN]")
	out = secretKVRe.ReplaceAllString(out, "${1}${2}[REDACTED_SECRET]")
	return out
}

// MaskEmail partially masks an email address for safe operational logs.
func MaskEmail(email string) string {
	parts := strings.Split(email, "@")
	if len(parts) != 2 {
		return "[REDACTED_EMAIL]"
	}
	local := parts[0]
	if len(local) <= 2 {
		return "**@" + parts[1]
	}
	return local[:2] + "***@" + parts[1]
}
