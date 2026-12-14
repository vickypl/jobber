package qa

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"jobber/internal/dedup"
	"jobber/internal/policy"
	"jobber/internal/store"
)

// QuestionClass corresponds to the 6 classes in Section 8.
type QuestionClass string

const (
	ClassDirectFact QuestionClass = "direct_fact"
	ClassDerived    QuestionClass = "derived"
	ClassNarrative  QuestionClass = "narrative"
	ClassSensitive  QuestionClass = "sensitive"
	ClassLegal      QuestionClass = "legal"
	ClassUnknown    QuestionClass = "unknown"
)

type AnswerOutcome struct {
	Question      string        `json:"question"`
	Class         QuestionClass `json:"class"`
	Category      string        `json:"category"`
	Scope         string        `json:"scope"`
	CanAutoFill   bool          `json:"can_auto_fill"`
	Value         string        `json:"value,omitempty"`
	Origin        string        `json:"origin,omitempty"` // fact | approved | generated
	FactIDs       []int64       `json:"fact_ids,omitempty"`
	EscalateReason string       `json:"escalate_reason,omitempty"`
}

var numberRe = regexp.MustCompile(`\b\d+(?:\.\d+)?\b`)

type Engine struct {
	repo   store.Repository
	policy *policy.Engine
}

func NewEngine(repo store.Repository, pol *policy.Engine) *Engine {
	return &Engine{repo: repo, policy: pol}
}

// NormalizeQuestion produces a canonical question key for approved_answers lookup.
func NormalizeQuestion(q string) string {
	s := strings.ToLower(strings.TrimSpace(q))
	s = strings.Trim(s, "*?:. ")
	return strings.Join(strings.Fields(s), " ")
}

// LegalHash computes SHA-256 of exact legal/certification text (Section 8: "store approval against a hash of the exact text").
func LegalHash(exactText string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(exactText)))
	return "hash:" + hex.EncodeToString(sum[:])
}

// Classify categorizes a form field label/prompt into Section 8 classes and policy categories, plus scope.
func Classify(question, companyName string) (QuestionClass, string, string) {
	ql := strings.ToLower(strings.TrimSpace(question))
	compScope := "company:" + dedup.NormalizeCompany(companyName)

	// Legal / consent declarations -> exact text hash scope
	if strings.Contains(ql, "i certify") || strings.Contains(ql, "i hereby") ||
		strings.Contains(ql, "privacy policy") || strings.Contains(ql, "terms of") ||
		strings.Contains(ql, "background check") || strings.Contains(ql, "consent") ||
		strings.Contains(ql, "acknowledge") {
		return ClassLegal, "legal_declaration", LegalHash(question)
	}

	// Sensitive questions
	if strings.Contains(ql, "criminal") || strings.Contains(ql, "felony") || strings.Contains(ql, "convicted") {
		return ClassSensitive, "criminal_history", "global"
	}
	if strings.Contains(ql, "gender") || strings.Contains(ql, "race") || strings.Contains(ql, "ethnicity") ||
		strings.Contains(ql, "veteran") || strings.Contains(ql, "disability") || strings.Contains(ql, "pronoun") {
		return ClassSensitive, "demographic", "global"
	}
	if strings.Contains(ql, "sponsorship") || strings.Contains(ql, "visa") {
		return ClassSensitive, "sponsorship", "global"
	}
	if strings.Contains(ql, "authorized to work") || strings.Contains(ql, "legally authorized") || strings.Contains(ql, "work authorization") {
		return ClassSensitive, "work_authorization", "global"
	}
	if strings.Contains(ql, "salary") || strings.Contains(ql, "ctc") || strings.Contains(ql, "compensation") || strings.Contains(ql, "pay expectation") {
		return ClassSensitive, "salary", "global"
	}

	// Company-scoped narrative ("Why this company?" is NEVER reused across companies — Section 8!)
	if strings.Contains(ql, "why ") && (strings.Contains(ql, "company") || strings.Contains(ql, "join us") ||
		(companyName != "" && strings.Contains(ql, strings.ToLower(companyName)))) {
		return ClassNarrative, "free_text_new", compScope
	}
	if strings.Contains(ql, "challenging project") || strings.Contains(ql, "tell us about") ||
		strings.Contains(ql, "cover letter") || strings.Contains(ql, "proud of") {
		return ClassNarrative, "free_text_new", "global"
	}

	// Derived skill years ("How many years of experience with <AnySkill>?")
	isOverallExp := ql == "total experience" || ql == "years of experience" ||
		strings.Contains(ql, "total years of experience") || strings.Contains(ql, "total experience")
	if !isOverallExp && strings.Contains(ql, "years") && (strings.Contains(ql, "experience with") ||
		strings.Contains(ql, "experience in") || strings.Contains(ql, "years of ") ||
		strings.Contains(ql, "years with ") || strings.Contains(ql, "years in ")) {
		return ClassDerived, "derived_skill_years", "global"
	}

	// Direct facts
	directKeywords := []string{
		"full name", "first name", "last name", "email", "phone", "mobile",
		"location", "city", "linkedin", "github", "portfolio", "website",
		"notice period", "total experience", "years of experience", "current title",
		"current company", "current employer", "degree", "education",
	}
	for _, kw := range directKeywords {
		if strings.Contains(ql, kw) || ql == strings.TrimSpace(kw) {
			return ClassDirectFact, "direct_fact", "global"
		}
	}

	return ClassUnknown, "unknown", "global"
}

// Answer resolves a single question strictly from verified candidate_facts or scoped approved_answers.
// Never fabricates values; escalates any missing/null fact or always_ask category without explicit approval.
func (e *Engine) Answer(ctx context.Context, candidateID int64, question, companyName string) AnswerOutcome {
	cls, category, scope := Classify(question, companyName)
	qNorm := NormalizeQuestion(question)

	out := AnswerOutcome{
		Question: question,
		Class:    cls,
		Category: category,
		Scope:    scope,
	}

	facts, _ := e.repo.ListFacts(ctx, candidateID)
	factByKey := make(map[string]store.CandidateFact, len(facts))
	for _, f := range facts {
		if f.Verified {
			factByKey[f.Key] = f
		}
	}

	// 1. Look up exact scoped approved answer first (respects company scope & legal exact text hash!)
	approvedList, _ := e.repo.ListApprovedAnswers(ctx, candidateID)
	for _, app := range approvedList {
		if cls == ClassLegal {
			if app.Scope == scope {
				out.CanAutoFill = true
				out.Value = app.Answer
				out.Origin = "approved"
				out.FactIDs = app.FactIDs
				return out
			}
			continue
		}
		if app.QuestionNorm == qNorm && app.Scope == scope {
			if err := GroundingCheck(app.Answer, facts, app.FactIDs); err != nil {
				out.CanAutoFill = false
				out.EscalateReason = "stored answer failed grounding verification: " + err.Error()
				return out
			}
			out.CanAutoFill = true
			out.Value = app.Answer
			out.Origin = "approved"
			out.FactIDs = app.FactIDs
			return out
		}
	}

	// 2. Legal, narrative without pre-approval, or policy `always_ask` categories MUST ask the user!
	if cls == ClassLegal {
		out.EscalateReason = "legal declaration requires explicit user approval against exact text hash"
		return out
	}
	if e.policy != nil && e.policy.ShouldAlwaysAsk(category) {
		out.EscalateReason = fmt.Sprintf("category '%s' is in automation.always_ask and has no approved answer for scope '%s'", category, scope)
		return out
	}

	// 3. Map Direct & Derived facts strictly from verified candidate_facts
	ql := strings.ToLower(question)
	lookup := func(key string) (string, int64, bool) {
		f, ok := factByKey[key]
		if !ok {
			return "", 0, false
		}
		return unquoteJSON(f.Value), f.ID, true
	}

	switch cls {
	case ClassDirectFact:
		var key string
		switch {
		case strings.Contains(ql, "first name"):
			key = "first_name"
		case strings.Contains(ql, "last name"):
			key = "last_name"
		case strings.Contains(ql, "full name") || ql == "name":
			key = "full_name"
		case strings.Contains(ql, "email"):
			key = "email"
		case strings.Contains(ql, "phone") || strings.Contains(ql, "mobile"):
			key = "phone"
		case strings.Contains(ql, "location") || strings.Contains(ql, "city"):
			key = "location"
		case strings.Contains(ql, "linkedin"):
			key = "linkedin_url"
		case strings.Contains(ql, "github"):
			key = "github_url"
		case strings.Contains(ql, "portfolio") || strings.Contains(ql, "website"):
			key = "portfolio_url"
		case strings.Contains(ql, "notice period"):
			key = "notice_period_days"
		case strings.Contains(ql, "total experience") || strings.Contains(ql, "years of experience"):
			key = "total_experience_years"
		case strings.Contains(ql, "current title"):
			key = "current_title"
		case strings.Contains(ql, "current company") || strings.Contains(ql, "current employer"):
			key = "current_company"
		case strings.Contains(ql, "degree") || strings.Contains(ql, "education"):
			key = "highest_degree"
		}
		if key != "" {
			if val, id, ok := lookup(key); ok && val != "" && val != "null" {
				out.CanAutoFill = true
				out.Value = val
				out.Origin = "fact"
				out.FactIDs = []int64{id}
				return out
			}
			out.EscalateReason = fmt.Sprintf("profile fact '%s' is null/unverified — agent must ask, never guess", key)
			return out
		}

	case ClassDerived:
		// Dynamically match ANY skill configured in profile.yaml (`skill.present.<name>` / `skill.years.<name>`)
		var knownSkills []string
		seenSk := make(map[string]bool)
		for k := range factByKey {
			var sk string
			if strings.HasPrefix(k, "skill.years.") {
				sk = strings.TrimPrefix(k, "skill.years.")
			} else if strings.HasPrefix(k, "skill.present.") {
				sk = strings.TrimPrefix(k, "skill.present.")
			}
			if sk != "" && !seenSk[sk] {
				seenSk[sk] = true
				knownSkills = append(knownSkills, sk)
			}
		}
		// Match longest skill name first (e.g. "spring boot" before "spring")
		for i := 0; i < len(knownSkills); i++ {
			for j := i + 1; j < len(knownSkills); j++ {
				if len(knownSkills[j]) > len(knownSkills[i]) {
					knownSkills[i], knownSkills[j] = knownSkills[j], knownSkills[i]
				}
			}
		}
		for _, sk := range knownSkills {
			if strings.Contains(ql, sk) {
				if val, id, ok := lookup("skill.years." + sk); ok && val != "" && val != "null" {
					out.CanAutoFill = true
					out.Value = val
					out.Origin = "fact"
					out.FactIDs = []int64{id}
					return out
				}
				out.EscalateReason = fmt.Sprintf("skill.years.%s is null in profile — fill exact years or answer manually", sk)
				return out
			}
		}
	}

	out.EscalateReason = "no verified fact or scoped approved answer found"
	return out
}

// GroundingCheck verifies that every number claimed in an answer appears in the referenced verified facts
// (Section 8: "A second check rejects claims (numbers, employers, technologies) absent from those facts").
func GroundingCheck(answer string, allFacts []store.CandidateFact, citedFactIDs []int64) error {
	nums := numberRe.FindAllString(answer, -1)
	if len(nums) == 0 {
		return nil
	}
	if len(citedFactIDs) == 0 {
		// Allow pure boolean/yes/no without numbers; numbers require cited facts!
		return fmt.Errorf("answer contains numbers %v without cited fact_ids", nums)
	}
	citedCorpus := ""
	idSet := make(map[int64]bool, len(citedFactIDs))
	for _, id := range citedFactIDs {
		idSet[id] = true
	}
	for _, f := range allFacts {
		if idSet[f.ID] {
			citedCorpus += " " + string(f.Value)
		}
	}
	for _, n := range nums {
		if !strings.Contains(citedCorpus, n) {
			return fmt.Errorf("ungrounded numeric claim '%s' absent from cited facts", n)
		}
	}
	return nil
}

// BuildManualAnswerPack generates a ready-to-paste grounded answer pack for manual applications
// (Decision D1: LinkedIn, Indeed, Naukri, Wellfound, or Discovery mode).
func (e *Engine) BuildManualAnswerPack(ctx context.Context, candidateID int64, jp store.JobPosting) map[string]string {
	standardPrompts := []string{
		"Full Name",
		"Email",
		"Phone",
		"Location",
		"Current Title",
		"Current Company",
		"Total Experience (Years)",
		"Notice Period",
		"LinkedIn URL",
		"GitHub URL",
		"Expected Compensation / CTC",
		"Authorized to work in India",
	}
	pack := make(map[string]string, len(standardPrompts)+2)
	pack["_Apply_URL"] = jp.ApplyURL
	if pack["_Apply_URL"] == "" {
		pack["_Apply_URL"] = jp.PostingURL
	}
	for _, prompt := range standardPrompts {
		res := e.Answer(ctx, candidateID, prompt, jp.CompanyName)
		if res.CanAutoFill {
			pack[prompt] = res.Value
		} else {
			pack[prompt] = "[NEEDS YOUR INPUT — " + res.EscalateReason + "]"
		}
	}
	if draft, err := e.DraftGroundedPitchWithGemini(ctx, candidateID, jp); err == nil && draft != "" {
		pack["Cover Note / Pitch Draft (Gemini — Review First)"] = draft
	}
	return pack
}

func unquoteJSON(raw json.RawMessage) string {
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	return strings.TrimSpace(string(raw))
}
