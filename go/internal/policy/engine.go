package policy

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"jobber/internal/config"
	"jobber/internal/store"
)

type Action string

const (
	ActionAllow Action = "allow"
	ActionAsk   Action = "ask"
	ActionDeny  Action = "deny"
)

type Decision struct {
	Action        Action `json:"action"`
	EffectiveMode string `json:"effective_mode"` // manual | discovery | assisted | autonomous | blocked
	AllowedDomain string `json:"allowed_domain"`
	Reason        string `json:"reason"`
}

// SubmitToken is issued ONLY by the Policy Engine (Section 3.1 & Section 9.4).
// Adapters refuse to click Submit unless they verify a valid, non-expired SubmitToken.
type SubmitToken struct {
	ApplicationID int64     `json:"application_id"`
	JobGroupID    int64     `json:"job_group_id"`
	AllowedDomain string    `json:"allowed_domain"`
	IssuedAt      time.Time `json:"issued_at"`
	ExpiresAt     time.Time `json:"expires_at"`
	Signature     string    `json:"signature"`
}

type Engine struct {
	mu     sync.RWMutex
	cfg    *config.AppConfig
	repo   store.Repository
	paused bool
}

func NewEngine(cfg *config.AppConfig, repo store.Repository) *Engine {
	return &Engine{cfg: cfg, repo: repo}
}

func (e *Engine) Pause() {
	e.mu.Lock()
	e.paused = true
	e.mu.Unlock()
}

func (e *Engine) Resume() {
	e.mu.Lock()
	e.paused = false
	e.mu.Unlock()
}

func (e *Engine) IsPaused() bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.paused
}

func (e *Engine) UpdateConfig(cfg *config.AppConfig) {
	e.mu.Lock()
	e.cfg = cfg
	e.mu.Unlock()
}

// ExtractHost parses the hostname of a posting/apply URL safely.
func ExtractHost(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Hostname() == "" {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

// LookupDomainPolicy checks domain_policies including parent-domain matching and hard D1 rules.
func (e *Engine) LookupDomainPolicy(rawURL string) (config.DomainPolicy, string) {
	e.mu.RLock()
	defer e.mu.RUnlock()

	host := ExtractHost(rawURL)
	if host == "" {
		return config.DomainPolicy{Policy: "manual", AllowCandidateData: false, Reason: "missing or invalid apply URL"}, ""
	}

	// Hard Decision D1 check first — impossible to bypass even by config mutation
	for d, reason := range config.ForcedManualDomains {
		if host == d || strings.HasSuffix(host, "."+d) {
			return config.DomainPolicy{Policy: "manual", AllowCandidateData: false, Reason: reason}, host
		}
	}

	if dp, ok := e.cfg.Rules.DomainPolicies[host]; ok {
		return dp, host
	}
	for domain, dp := range e.cfg.Rules.DomainPolicies {
		if strings.HasSuffix(host, "."+strings.ToLower(domain)) {
			return dp, host
		}
	}

	// Section 0: "The absence of an explicit ban on an employer site is not permission. Keep a per-domain policy."
	return config.DomainPolicy{
		Policy:             "manual",
		AllowCandidateData: false,
		Reason:             "domain not in allow-list (Section 0 & 13: default to manual until domain is reviewed)",
	}, host
}

// EvaluateApplication determines whether an application can run autonomously, needs assisted review,
// must go to the manual queue (e.g. LinkedIn/Indeed/Naukri), or is denied by caps/score/kill-switch.
func (e *Engine) EvaluateApplication(ctx context.Context, candidateID, companyID int64, atsType, targetURL string, matchScore int) Decision {
	e.mu.RLock()
	paused := e.paused
	rules := e.cfg.Rules.Automation
	e.mu.RUnlock()

	if paused {
		return Decision{Action: ActionDeny, EffectiveMode: "blocked", Reason: "system is paused via kill switch"}
	}

	dp, host := e.LookupDomainPolicy(targetURL)
	if dp.Policy == "blocked" {
		return Decision{Action: ActionDeny, EffectiveMode: "blocked", AllowedDomain: host, Reason: dp.Reason}
	}
	if dp.Policy == "manual" || !dp.AllowCandidateData {
		return Decision{
			Action:        ActionAsk,
			EffectiveMode: "manual",
			AllowedDomain: host,
			Reason:        dp.Reason,
		}
	}

	if rules.Mode == "discovery" {
		return Decision{
			Action:        ActionAsk,
			EffectiveMode: "discovery",
			AllowedDomain: host,
			Reason:        "automation.mode is 'discovery': jobs are scored and prepared as Manual Answer Packs without browser submission",
		}
	}

	if matchScore < rules.ShortlistMinScore {
		return Decision{
			Action:        ActionDeny,
			EffectiveMode: "blocked",
			AllowedDomain: host,
			Reason:        fmt.Sprintf("match score %d is below shortlist_min_score (%d)", matchScore, rules.ShortlistMinScore),
		}
	}

	// Daily submit cap & 30-day per-company cap (Section 6)
	todaySubmits, _ := e.repo.CountTodaySubmits(ctx, candidateID)
	if todaySubmits >= rules.DailySubmitCap {
		return Decision{
			Action:        ActionDeny,
			EffectiveMode: "blocked",
			AllowedDomain: host,
			Reason:        fmt.Sprintf("daily_submit_cap reached (%d/%d)", todaySubmits, rules.DailySubmitCap),
		}
	}

	if companyID > 0 {
		compSubmits, _ := e.repo.CountCompanySubmits30d(ctx, candidateID, companyID)
		if compSubmits >= rules.PerCompanyCap30d {
			return Decision{
				Action:        ActionDeny,
				EffectiveMode: "blocked",
				AllowedDomain: host,
				Reason:        fmt.Sprintf("per_company_cap_30d reached (%d/%d in last 30 days)", compSubmits, rules.PerCompanyCap30d),
			}
		}
	}

	// Check adapter promotion & circuit breaker rules for Autonomous mode (Section 2 & Section 14)
	if rules.Mode == "autonomous" && dp.Policy == "autonomous" {
		cleanStreak, recentFailures, _ := e.repo.GetAdapterCleanStreak(ctx, atsType)
		if recentFailures >= rules.CircuitBreakerFailureLimit {
			return Decision{
				Action:        ActionAsk,
				EffectiveMode: "assisted",
				AllowedDomain: host,
				Reason:        fmt.Sprintf("circuit breaker tripped for '%s' (%d consecutive failures): downgraded to assisted", atsType, recentFailures),
			}
		}
		if matchScore < rules.AutonomousMinScore {
			return Decision{
				Action:        ActionAsk,
				EffectiveMode: "assisted",
				AllowedDomain: host,
				Reason:        fmt.Sprintf("score %d < autonomous_min_score (%d): requires assisted approval", matchScore, rules.AutonomousMinScore),
			}
		}
		if cleanStreak < rules.PromotionRequiredCleanApps {
			return Decision{
				Action:        ActionAsk,
				EffectiveMode: "assisted",
				AllowedDomain: host,
				Reason:        fmt.Sprintf("promotion rule (Section 2): adapter '%s' has %d/%d consecutive zero-correction assisted reviews", atsType, cleanStreak, rules.PromotionRequiredCleanApps),
			}
		}
		return Decision{
			Action:        ActionAllow,
			EffectiveMode: "autonomous",
			AllowedDomain: host,
			Reason:        "autonomous policy checks passed",
		}
	}

	return Decision{
		Action:        ActionAsk,
		EffectiveMode: "assisted",
		AllowedDomain: host,
		Reason:        "assisted mode: browser fills and verifies read-back, then waits for human approval before submit",
	}
}

// CheckLLMBudget enforces the daily USD spend cap in code (Section 1.2 & Section 14).
func (e *Engine) CheckLLMBudget(ctx context.Context) error {
	e.mu.RLock()
	capUSD := e.cfg.Rules.Automation.DailyLLMBudgetUSD
	e.mu.RUnlock()

	spent, err := e.repo.GetTodayLLMSpendUSD(ctx)
	if err != nil {
		return err
	}
	if spent >= capUSD {
		return fmt.Errorf("daily LLM spend cap reached ($%.2f / $%.2f): answering paused, discovery continues", spent, capUSD)
	}
	return nil
}

// ShouldAlwaysAsk checks whether a question category is listed in automation.always_ask (Section 6).
func (e *Engine) ShouldAlwaysAsk(category string) bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	for _, c := range e.cfg.Rules.Automation.AlwaysAsk {
		if strings.EqualFold(strings.TrimSpace(c), strings.TrimSpace(category)) {
			return true
		}
	}
	return false
}

// IssueSubmitToken is the sole code path that can authorize clicking Submit (Section 3.1 & Section 9.4).
// Refuses if paused, dry_run is enabled, application already has submit_intent_at (crash resubmit block),
// or human approval is missing in Assisted mode.
func (e *Engine) IssueSubmitToken(ctx context.Context, app store.Application, targetURL string, humanApproved bool) (SubmitToken, error) {
	e.mu.RLock()
	paused := e.paused
	dryRun := e.cfg.Rules.Automation.DryRun
	secret := e.cfg.Env.PolicySigningSecret
	e.mu.RUnlock()

	if paused {
		return SubmitToken{}, errors.New("policy denied: kill switch is active")
	}
	if dryRun {
		return SubmitToken{}, errors.New("policy denied: dry_run mode is enabled (forms can fill, submit is blocked)")
	}
	// Section 14: "Crash after submit_intent -> Never resubmit."
	if app.SubmitIntentAt != nil {
		return SubmitToken{}, errors.New("policy denied: submit_intent_at is already set — refusing duplicate submission")
	}

	dec := e.EvaluateApplication(ctx, app.CandidateID, 0, app.ATSType, targetURL, app.MatchScore)
	if dec.Action == ActionDeny || dec.EffectiveMode == "manual" || dec.EffectiveMode == "discovery" {
		return SubmitToken{}, fmt.Errorf("policy denied submit for mode '%s': %s", dec.EffectiveMode, dec.Reason)
	}
	if dec.EffectiveMode == "assisted" && !humanApproved {
		return SubmitToken{}, errors.New("policy denied: assisted mode requires explicit user approval before submit")
	}

	now := time.Now().UTC()
	tok := SubmitToken{
		ApplicationID: app.ID,
		JobGroupID:    app.JobGroupID,
		AllowedDomain: dec.AllowedDomain,
		IssuedAt:      now,
		ExpiresAt:     now.Add(3 * time.Minute),
	}
	tok.Signature = signToken(secret, tok)
	return tok, nil
}

// VerifySubmitToken validates an issued token's HMAC signature and expiry.
func (e *Engine) VerifySubmitToken(tok SubmitToken, targetDomain string) error {
	e.mu.RLock()
	secret := e.cfg.Env.PolicySigningSecret
	paused := e.paused
	e.mu.RUnlock()

	if paused {
		return errors.New("system paused")
	}
	if time.Now().UTC().After(tok.ExpiresAt) {
		return errors.New("submit token expired")
	}
	if !strings.EqualFold(tok.AllowedDomain, targetDomain) && !strings.HasSuffix(strings.ToLower(targetDomain), "."+strings.ToLower(tok.AllowedDomain)) {
		return fmt.Errorf("submit token domain mismatch: allowed %s, got %s", tok.AllowedDomain, targetDomain)
	}
	expected := signToken(secret, tok)
	if !hmac.Equal([]byte(expected), []byte(tok.Signature)) {
		return errors.New("invalid submit token signature")
	}
	return nil
}

func signToken(secret string, tok SubmitToken) string {
	payload := fmt.Sprintf("%d|%d|%s|%d|%d",
		tok.ApplicationID, tok.JobGroupID, tok.AllowedDomain, tok.IssuedAt.Unix(), tok.ExpiresAt.Unix())
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(payload))
	return hex.EncodeToString(mac.Sum(nil))
}
