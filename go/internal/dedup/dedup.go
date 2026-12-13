package dedup

import (
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"regexp"
	"strings"
)

var (
	nonAlphaNumRe = regexp.MustCompile(`[^a-z0-9\s]+`)
	multiSpaceRe  = regexp.MustCompile(`\s+`)
	corpSuffixes  = []string{" private limited", " pvt ltd", " inc", " llc", " ltd", " corp", " corporation", " technologies", " tech"}
	trackingParams = map[string]bool{
		"utm_source": true, "utm_medium": true, "utm_campaign": true, "utm_term": true, "utm_content": true,
		"gh_src": true, "ref": true, "referrer": true, "source": true, "src": true,
		"fbclid": true, "gclid": true, "li_fat_id": true, "trk": true, "trackingid": true,
	}
)

// NormalizeCompany produces a stable canonical company key (e.g. "Stripe, Inc." -> "stripe").
func NormalizeCompany(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	s = nonAlphaNumRe.ReplaceAllString(s, " ")
	s = multiSpaceRe.ReplaceAllString(s, " ")
	s = strings.TrimSpace(s)
	for _, suf := range corpSuffixes {
		if strings.HasSuffix(s, suf) {
			s = strings.TrimSpace(strings.TrimSuffix(s, suf))
		}
	}
	return strings.ReplaceAll(s, " ", "-")
}

// NormalizeTitle canonicalizes role titles for grouping ("Sr. Backend SWE (Go)" -> "senior backend software engineer go").
func NormalizeTitle(title string) string {
	s := strings.ToLower(strings.TrimSpace(title))
	s = strings.ReplaceAll(s, "sr.", "senior")
	s = strings.ReplaceAll(s, "sr ", "senior ")
	s = strings.ReplaceAll(s, "swe", "software engineer")
	s = strings.ReplaceAll(s, "sde", "software development engineer")
	s = nonAlphaNumRe.ReplaceAllString(s, " ")
	s = multiSpaceRe.ReplaceAllString(s, " ")
	return strings.TrimSpace(s)
}

// CanonicalURL strips tracking parameters and fragments to detect duplicate apply URLs (Section 7.2 #2).
func CanonicalURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return strings.ToLower(raw)
	}
	u.Fragment = ""
	u.Host = strings.ToLower(u.Host)
	q := u.Query()
	for k := range q {
		kl := strings.ToLower(k)
		if trackingParams[kl] || strings.HasPrefix(kl, "utm_") {
			q.Del(k)
		}
	}
	u.RawQuery = q.Encode()
	u.Path = strings.TrimRight(u.Path, "/")
	return u.String()
}

// HashDescription computes a SHA-256 hash of normalized description text to detect edits (Section 7.1 #3).
func HashDescription(desc string) string {
	norm := multiSpaceRe.ReplaceAllString(strings.ToLower(strings.TrimSpace(desc)), " ")
	sum := sha256.Sum256([]byte(norm))
	return hex.EncodeToString(sum[:])
}

// TokenJaccard computes word-set Jaccard similarity in [0.0, 1.0] for fuzzy title & description matching.
func TokenJaccard(a, b string) float64 {
	ta := tokenSet(a)
	tb := tokenSet(b)
	if len(ta) == 0 || len(tb) == 0 {
		return 0
	}
	inter := 0
	for k := range ta {
		if tb[k] {
			inter++
		}
	}
	union := len(ta) + len(tb) - inter
	if union == 0 {
		return 0
	}
	return float64(inter) / float64(union)
}

type FuzzyDecision string

const (
	FuzzyNoMatch   FuzzyDecision = "distinct"
	FuzzySameRole  FuzzyDecision = "duplicate"
	FuzzyUncertain FuzzyDecision = "uncertain" // Section 7.2 #4: "Uncertain matches go to you"
)

// ComparePostings evaluates Stage 3 fuzzy deduplication when exact external_id and canonical URL did not match.
func ComparePostings(compA, locA, titleA, descA, compB, locB, titleB, descB string) FuzzyDecision {
	if NormalizeCompany(compA) != NormalizeCompany(compB) {
		return FuzzyNoMatch
	}
	la := strings.ToLower(strings.TrimSpace(locA))
	lb := strings.ToLower(strings.TrimSpace(locB))
	if la != "" && lb != "" && !strings.Contains(la, lb) && !strings.Contains(lb, la) {
		return FuzzyNoMatch
	}
	titleSim := TokenJaccard(NormalizeTitle(titleA), NormalizeTitle(titleB))
	descSim := TokenJaccard(descA, descB)
	if titleSim >= 0.75 && (descSim >= 0.65 || descA == "" || descB == "") {
		return FuzzySameRole
	}
	if titleSim >= 0.55 && descSim >= 0.45 {
		return FuzzyUncertain
	}
	return FuzzyNoMatch
}

func tokenSet(s string) map[string]bool {
	clean := nonAlphaNumRe.ReplaceAllString(strings.ToLower(s), " ")
	fields := strings.Fields(clean)
	out := make(map[string]bool, len(fields))
	for _, f := range fields {
		if len(f) > 1 {
			out[f] = true
		}
	}
	return out
}
