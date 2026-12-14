package matching

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"

	"jobber/internal/config"
	"jobber/internal/dedup"
	"jobber/internal/store"
)

const ScorerVersion = "v1.0-deterministic"

// ScoreBreakdown holds the exact Section 7.3 Stage 1 & Stage 2 breakdown.
type ScoreBreakdown struct {
	PassedHardFilters bool     `json:"passed_hard_filters"`
	RejectReasons     []string `json:"reject_reasons,omitempty"`
	SkillsScore       int      `json:"skills_score"`       // Max 35
	ExperienceScore   int      `json:"experience_score"`   // Max 20
	TitleScore        int      `json:"title_score"`        // Max 15
	SemanticScore     int      `json:"semantic_score"`     // Max 10
	DomainScore       int      `json:"domain_score"`       // Max 10
	CompensationScore int      `json:"compensation_score"` // Max 10 (5 neutral if unknown)
	MatchedSkills     []string `json:"matched_skills,omitempty"`
	MissingSkills     []string `json:"missing_skills,omitempty"`
}

var commonBackendSkills = []string{
	"go", "golang", "java", "python", "kafka", "postgresql", "postgres", "kubernetes", "k8s",
	"docker", "grpc", "redis", "aws", "gcp", "azure", "microservices", "sql", "temporal", "rust",
}

// Score evaluates a JobPosting against CandidateProfile & PreferencesConfig deterministically (Section 7.3).
func Score(jp store.JobPosting, cfg *config.AppConfig, alreadyApplied bool) store.MatchResult {
	prof := cfg.Profile.Candidate
	prefs := cfg.Rules.Preferences
	bd := ScoreBreakdown{PassedHardFilters: true}

	fullText := strings.ToLower(jp.Title + " " + jp.Description + " " + jp.Location + " " + jp.WorkMode)

	// --- STAGE 1: Hard Filters (Section 7.3) ---
	if alreadyApplied {
		bd.PassedHardFilters = false
		bd.RejectReasons = append(bd.RejectReasons, "already applied to this job group")
	}

	compNorm := dedup.NormalizeCompany(jp.CompanyName)
	for _, blocked := range prefs.CompanyBlocklist {
		if compNorm != "" && compNorm == dedup.NormalizeCompany(blocked) {
			bd.PassedHardFilters = false
			bd.RejectReasons = append(bd.RejectReasons, fmt.Sprintf("company '%s' is on blocklist", jp.CompanyName))
		}
	}

	for _, kw := range prefs.KeywordBlocklist {
		kwLower := strings.ToLower(strings.TrimSpace(kw))
		if kwLower != "" && strings.Contains(fullText, kwLower) {
			bd.PassedHardFilters = false
			bd.RejectReasons = append(bd.RejectReasons, fmt.Sprintf("blocked keyword '%s'", kw))
		}
	}

	// Location filter (passes if job location is empty/unspecified, matches a configured location, or is remote)
	if len(prefs.Locations) > 0 && strings.TrimSpace(jp.Location) != "" {
		locLower := strings.ToLower(jp.Location)
		locOK := strings.Contains(locLower, "remote") || strings.Contains(locLower, "anywhere")
		for _, allowed := range prefs.Locations {
			al := strings.ToLower(strings.TrimSpace(allowed))
			if al != "" && (strings.Contains(locLower, al) || strings.Contains(al, locLower)) {
				locOK = true
				break
			}
		}
		if !locOK {
			bd.PassedHardFilters = false
			bd.RejectReasons = append(bd.RejectReasons, fmt.Sprintf("location '%s' outside configured locations", jp.Location))
		}
	}

	// Work mode filter (only rejects when job explicitly specifies an incompatible work_mode like "onsite" if only remote/hybrid allowed)
	if len(prefs.WorkModes) > 0 && strings.TrimSpace(jp.WorkMode) != "" {
		wm := strings.ToLower(strings.TrimSpace(jp.WorkMode))
		modeOK := false
		for _, allowed := range prefs.WorkModes {
			if strings.EqualFold(wm, strings.TrimSpace(allowed)) {
				modeOK = true
				break
			}
		}
		if !modeOK {
			bd.PassedHardFilters = false
			bd.RejectReasons = append(bd.RejectReasons, fmt.Sprintf("work mode '%s' not in %v", jp.WorkMode, prefs.WorkModes))
		}
	}

	// Experience range filter
	if len(prefs.ExperienceRange) == 2 {
		minPref, maxPref := prefs.ExperienceRange[0], prefs.ExperienceRange[1]
		if jp.ExpMin != nil && *jp.ExpMin > maxPref {
			bd.PassedHardFilters = false
			bd.RejectReasons = append(bd.RejectReasons, fmt.Sprintf("minimum required experience %.1fy exceeds max %.1fy", *jp.ExpMin, maxPref))
		}
		if jp.ExpMax != nil && *jp.ExpMax < minPref {
			bd.PassedHardFilters = false
			bd.RejectReasons = append(bd.RejectReasons, fmt.Sprintf("maximum role experience %.1fy below min %.1fy", *jp.ExpMax, minPref))
		}
	}

	if !bd.PassedHardFilters {
		raw, _ := json.Marshal(bd)
		return store.MatchResult{
			JobPostingID:  jp.ID,
			Score:         0,
			PassedFilters: false,
			Breakdown:     raw,
			Explanation:   "Rejected by Stage 1 hard filters: " + strings.Join(bd.RejectReasons, "; "),
			ScorerVersion: ScorerVersion,
		}
	}

	// --- STAGE 2: Deterministic Weighted Score (Section 7.3) ---
	// 1. Required skills covered (Weight: 35)
	// Dynamically combines built-in backend dictionary + every custom skill from profile.yaml and rules.yaml!
	candSkills := make(map[string]bool)
	skillDictionary := append([]string{}, commonBackendSkills...)
	addCandidateSkill := func(rawName string) {
		n := canonicalSkill(strings.ToLower(strings.TrimSpace(rawName)))
		if n == "" {
			return
		}
		candSkills[n] = true
		skillDictionary = append(skillDictionary, n)
		if n == "go" {
			candSkills["golang"] = true
		}
		if n == "postgresql" {
			candSkills["postgres"] = true
		}
		if n == "kubernetes" {
			candSkills["k8s"] = true
		}
	}
	for _, s := range prof.Skills {
		addCandidateSkill(s.Name)
	}
	for _, s := range prefs.Skills {
		addCandidateSkill(s)
	}

	var requiredInJD []string
	seenCanonical := make(map[string]bool)
	for _, sk := range skillDictionary {
		if containsWord(fullText, sk) {
			canon := canonicalSkill(sk)
			if !seenCanonical[canon] {
				seenCanonical[canon] = true
				requiredInJD = append(requiredInJD, canon)
			}
		}
	}
	if len(requiredInJD) == 0 {
		// Neutral baseline when JD mentions no specific tech keywords
		bd.SkillsScore = 22
	} else {
		for _, req := range requiredInJD {
			if candSkills[req] {
				bd.MatchedSkills = append(bd.MatchedSkills, req)
			} else {
				bd.MissingSkills = append(bd.MissingSkills, req)
			}
		}
		ratio := float64(len(bd.MatchedSkills)) / float64(len(requiredInJD))
		bd.SkillsScore = int(math.Round(ratio * 35.0))
	}

	// 2. Experience and seniority fit (Weight: 20)
	candExp := 5.0
	if prof.TotalExperienceYears != nil {
		candExp = *prof.TotalExperienceYears
	}
	bd.ExperienceScore = scoreExperience(candExp, jp.ExpMin, jp.ExpMax, jp.Title)

	// 3. Title and role similarity (Weight: 15)
	normJobTitle := dedup.NormalizeTitle(jp.Title)
	bestTitleSim := 0.0
	allTargetTitles := append([]string{prof.CurrentTitle}, prefs.Titles...)
	for _, t := range allTargetTitles {
		nt := dedup.NormalizeTitle(t)
		if nt == "" {
			continue
		}
		if strings.Contains(normJobTitle, nt) || strings.Contains(nt, normJobTitle) {
			bestTitleSim = 1.0
			break
		}
		sim := dedup.TokenJaccard(normJobTitle, nt)
		if sim > bestTitleSim {
			bestTitleSim = sim
		}
	}
	bd.TitleScore = int(math.Round(bestTitleSim * 15.0))

	// 4. Semantic similarity via cosine over TF bag-of-words vector (Weight: 10)
	profileDoc := prof.CurrentTitle + " " + strings.Join(prefs.Titles, " ")
	for _, s := range prof.Skills {
		profileDoc += " " + s.Name
	}
	for _, st := range prof.ProjectStories {
		profileDoc += " " + st.Title + " " + strings.Join(st.Technologies, " ")
	}
	cos := cosineTF(profileDoc, jp.Title+" "+jp.Description)
	bd.SemanticScore = clampInt(int(math.Round(math.Min(1.0, cos*2.2)*10.0)), 0, 10)

	// 5. Domain and company preference (Weight: 10)
	domainHits := 0
	for _, d := range prefs.PreferredDomains {
		if d != "" && strings.Contains(fullText, strings.ToLower(d)) {
			domainHits++
		}
	}
	if domainHits >= 2 {
		bd.DomainScore = 10
	} else if domainHits == 1 {
		bd.DomainScore = 8
	} else {
		bd.DomainScore = 5
	}

	// 6. Compensation fit — neutral (5/10) if unknown (Section 7.3)
	bd.CompensationScore = scoreCompensation(jp.Salary, prof.Compensation)

	total := clampInt(
		bd.SkillsScore+bd.ExperienceScore+bd.TitleScore+bd.SemanticScore+bd.DomainScore+bd.CompensationScore,
		0, 100,
	)

	raw, _ := json.Marshal(bd)
	explanation := fmt.Sprintf(
		"Score %d/100 — Skills %d/35 (matched: %v), Experience %d/20, Title %d/15, Semantic %d/10, Domain %d/10, Comp %d/10.",
		total, bd.SkillsScore, bd.MatchedSkills, bd.ExperienceScore, bd.TitleScore, bd.SemanticScore, bd.DomainScore, bd.CompensationScore,
	)

	return store.MatchResult{
		JobPostingID:  jp.ID,
		Score:         total,
		PassedFilters: true,
		Breakdown:     raw,
		Explanation:   explanation,
		ScorerVersion: ScorerVersion,
	}
}

func canonicalSkill(sk string) string {
	switch sk {
	case "golang":
		return "go"
	case "postgres":
		return "postgresql"
	case "k8s":
		return "kubernetes"
	default:
		return sk
	}
}

func containsWord(haystack, word string) bool {
	idx := strings.Index(haystack, word)
	for idx != -1 {
		beforeOK := idx == 0 || !isWordChar(haystack[idx-1])
		end := idx + len(word)
		afterOK := end == len(haystack) || !isWordChar(haystack[end])
		if beforeOK && afterOK {
			return true
		}
		next := strings.Index(haystack[end:], word)
		if next == -1 {
			break
		}
		idx = end + next
	}
	return false
}

func isWordChar(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9')
}

func scoreExperience(candExp float64, expMin, expMax *float64, title string) int {
	if expMin != nil || expMax != nil {
		lo := 0.0
		hi := 30.0
		if expMin != nil {
			lo = *expMin
		}
		if expMax != nil {
			hi = *expMax
		}
		if candExp >= lo && candExp <= hi {
			return 20
		}
		diff := math.Min(math.Abs(candExp-lo), math.Abs(candExp-hi))
		if diff <= 1.5 {
			return 14
		}
		return 8
	}
	tl := strings.ToLower(title)
	if strings.Contains(tl, "intern") || strings.Contains(tl, "graduate") {
		return 4
	}
	if strings.Contains(tl, "director") || strings.Contains(tl, "vp") || strings.Contains(tl, "vice president") {
		return 5
	}
	if strings.Contains(tl, "senior") || strings.Contains(tl, "ii") || strings.Contains(tl, "backend") || strings.Contains(tl, "sde") {
		return 18
	}
	return 15
}

func scoreCompensation(salaryRaw json.RawMessage, comp config.CompensationConfig) int {
	if len(salaryRaw) == 0 || comp.ExpectedCTC == nil {
		return 5 // Neutral if unknown (Section 7.3)
	}
	var sal struct {
		Max float64 `json:"max"`
		Min float64 `json:"min"`
	}
	if err := json.Unmarshal(salaryRaw, &sal); err != nil || (sal.Max == 0 && sal.Min == 0) {
		return 5
	}
	target := *comp.ExpectedCTC
	offerTop := sal.Max
	if offerTop == 0 {
		offerTop = sal.Min
	}
	if offerTop >= target {
		return 10
	}
	if offerTop >= target*0.85 {
		return 7
	}
	return 2
}

func cosineTF(a, b string) float64 {
	va := tfMap(a)
	vb := tfMap(b)
	if len(va) == 0 || len(vb) == 0 {
		return 0
	}
	var dot, na, nb float64
	for k, v := range va {
		na += v * v
		if bv, ok := vb[k]; ok {
			dot += v * bv
		}
	}
	for _, v := range vb {
		nb += v * v
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / (math.Sqrt(na) * math.Sqrt(nb))
}

func tfMap(s string) map[string]float64 {
	out := make(map[string]float64)
	for _, tok := range strings.Fields(strings.ToLower(s)) {
		tok = strings.Trim(tok, ".,;:!?()[]{}\"'")
		if len(tok) > 2 {
			out[tok]++
		}
	}
	return out
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
