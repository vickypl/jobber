package workflow

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	"jobber/internal/config"
	"jobber/internal/notify"
	"jobber/internal/policy"
	"jobber/internal/qa"
	"jobber/internal/store"
)

// ValidTransitions enforces the exact state diagram in Section 9.1.
var ValidTransitions = map[string]map[string]bool{
	store.StatusDiscovered:       {store.StatusShortlisted: true, store.StatusFailed: true},
	store.StatusShortlisted:      {store.StatusReady: true, store.StatusInProgress: true, store.StatusNeedsManual: true, store.StatusFailed: true},
	store.StatusReady:            {store.StatusInProgress: true, store.StatusNeedsManual: true, store.StatusFailed: true},
	store.StatusInProgress:       {store.StatusNeedsManual: true, store.StatusAwaitingApproval: true, store.StatusSubmitting: true, store.StatusFailed: true},
	store.StatusNeedsManual:      {store.StatusInProgress: true, store.StatusAwaitingApproval: true, store.StatusApplied: true, store.StatusFailed: true},
	store.StatusAwaitingApproval: {store.StatusInProgress: true, store.StatusSubmitting: true, store.StatusFailed: true},
	store.StatusSubmitting:       {store.StatusApplied: true, store.StatusUnconfirmed: true, store.StatusFailed: true},
	store.StatusUnconfirmed:      {store.StatusApplied: true, store.StatusNeedsManual: true},
	store.StatusApplied:          {store.StatusInterview: true, store.StatusRejected: true},
}

func CanTransition(from, to string) bool {
	if from == to {
		return true
	}
	allowed, ok := ValidTransitions[from]
	return ok && allowed[to]
}

// EvaluateEvidenceStrength implements Section 9.3:
// "Applied requires strong evidence. Otherwise the record is Unconfirmed."
// - portal_listing -> Strong
// - confirmation_email -> Strong
// - confirmation_page AND submit_http_2xx together -> Strong
// - Only one of page text or network response -> Weak
// - Button clicked -> None
func EvaluateEvidenceStrength(items []store.Evidence) bool {
	hasPage := false
	hasHTTP2xx := false
	for _, ev := range items {
		if ev.Strength == "strong" && (ev.Kind == "portal_listing" || ev.Kind == "confirmation_email" || ev.Kind == "page_and_network") {
			return true
		}
		if ev.Kind == "confirmation_page" {
			hasPage = true
		}
		if ev.Kind == "submit_http_2xx" {
			hasHTTP2xx = true
		}
	}
	return hasPage && hasHTTP2xx
}

type BrowserFillRequest struct {
	ApplicationID int64             `json:"application_id"`
	ATSType       string            `json:"ats_type"`
	ApplyURL      string            `json:"apply_url"`
	AllowedDomain string            `json:"allowed_domain"`
	CompanyName   string            `json:"company_name"`
	JobTitle      string            `json:"job_title"`
	ResumePath    string            `json:"resume_path"`
	Facts         map[string]string `json:"facts"`
	DryRun        bool              `json:"dry_run"`
}

type BrowserFillResponse struct {
	Status       string `json:"status"` // filled_ready | needs_manual | failed
	ManualReason string `json:"manual_reason,omitempty"`
	ManualPrompt string `json:"manual_prompt,omitempty"`
	FilledFields []struct {
		Label      string  `json:"label"`
		Value      string  `json:"value"`
		Origin     string  `json:"origin"`
		FactIDs    []int64 `json:"fact_ids"`
		ReadBackOK bool    `json:"read_back_ok"`
	} `json:"filled_fields,omitempty"`
	Checkpoint json.RawMessage `json:"checkpoint,omitempty"`
	Error      string          `json:"error,omitempty"`
}

type BrowserSubmitRequest struct {
	ApplicationID int64              `json:"application_id"`
	ATSType       string             `json:"ats_type"`
	ApplyURL      string             `json:"apply_url"`
	SubmitToken   policy.SubmitToken `json:"submit_token"`
}

type BrowserSubmitResponse struct {
	ConfirmationPage   bool   `json:"confirmation_page"`
	SubmitHTTP2xx      bool   `json:"submit_http_2xx"`
	PortalListed       bool   `json:"portal_listed"`
	ScreenshotArtifact string `json:"screenshot_artifact,omitempty"`
	Error              string `json:"error,omitempty"`
}

type Orchestrator struct {
	cfg      *config.AppConfig
	repo     store.Repository
	policy   *policy.Engine
	qa       *qa.Engine
	notifier *notify.Notifier
	client   *http.Client

	locksMu    sync.Mutex
	groupLocks map[string]*sync.Mutex
}

func NewOrchestrator(cfg *config.AppConfig, repo store.Repository, pol *policy.Engine, qaEng *qa.Engine, notif *notify.Notifier) *Orchestrator {
	return &Orchestrator{
		cfg:        cfg,
		repo:       repo,
		policy:     pol,
		qa:         qaEng,
		notifier:   notif,
		client:     &http.Client{Timeout: 90 * time.Second},
		groupLocks: make(map[string]*sync.Mutex),
	}
}

func (o *Orchestrator) lockGroup(candidateID, jobGroupID int64) func() {
	key := fmt.Sprintf("%d:%d", candidateID, jobGroupID)
	o.locksMu.Lock()
	m, ok := o.groupLocks[key]
	if !ok {
		m = &sync.Mutex{}
		o.groupLocks[key] = m
	}
	o.locksMu.Unlock()
	m.Lock()
	return m.Unlock
}

// RecoverInterrupted handles Section 1.2 & Section 14 crash recovery on startup:
// - If an application crashed in `submitting` AFTER `submit_intent_at` was set -> NEVER resubmit!
//   Moves immediately to `unconfirmed` and creates a verification watch event.
func (o *Orchestrator) RecoverInterrupted(ctx context.Context) (int, error) {
	apps, err := o.repo.ListApplications(ctx, store.ApplicationFilter{})
	if err != nil {
		return 0, err
	}
	recovered := 0
	for _, app := range apps {
		if app.Status == store.StatusSubmitting && app.SubmitIntentAt != nil {
			app.Status = store.StatusUnconfirmed
			_ = o.repo.UpdateApplication(ctx, app)
			_ = o.repo.AppendEvent(ctx, app.ID, "crash_recovery_no_resubmit", map[string]any{
				"submit_intent_at": app.SubmitIntentAt,
				"action":           "moved to unconfirmed without resubmitting per Section 14",
			})
			recovered++
		}
	}
	return recovered, nil
}

// StartOrAdvance runs the Section 9.2 execution lifecycle up to pre-submit review (or Manual Answer Pack).
func (o *Orchestrator) StartOrAdvance(ctx context.Context, appID int64) (store.ApplicationDetail, error) {
	app, err := o.repo.GetApplication(ctx, appID)
	if err != nil {
		return store.ApplicationDetail{}, err
	}
	unlock := o.lockGroup(app.CandidateID, app.JobGroupID)
	defer unlock()

	// Re-read inside lock
	app, err = o.repo.GetApplication(ctx, appID)
	if err != nil {
		return store.ApplicationDetail{}, err
	}
	if app.SubmitIntentAt != nil {
		return o.repo.GetApplicationDetail(ctx, appID)
	}

	jp, err := o.repo.GetJobPosting(ctx, app.JobPostingID)
	if err != nil {
		return store.ApplicationDetail{}, err
	}
	if jp.ClosedAt != nil {
		app.Status = store.StatusFailed
		_ = o.repo.UpdateApplication(ctx, app)
		_ = o.repo.AppendEvent(ctx, app.ID, "job_closed", map[string]string{"reason": "posting marked closed"})
		return o.repo.GetApplicationDetail(ctx, appID)
	}

	targetURL := jp.ApplyURL
	if targetURL == "" {
		targetURL = jp.PostingURL
	}

	dec := o.policy.EvaluateApplication(ctx, app.CandidateID, 0, app.ATSType, targetURL, app.MatchScore)
	if dec.Action == policy.ActionDeny {
		_ = o.repo.AppendEvent(ctx, app.ID, "policy_denied", dec)
		return store.ApplicationDetail{}, fmt.Errorf("policy denied: %s", dec.Reason)
	}

	// Manual mode (Decision D1: LinkedIn/Indeed/Naukri/Wellfound or Discovery mode):
	// Prepare grounded Manual Answer Pack and place in Manual Queue!
	if dec.EffectiveMode == "manual" || dec.EffectiveMode == "discovery" {
		pack := o.qa.BuildManualAnswerPack(ctx, app.CandidateID, jp)
		for field, val := range pack {
			if field == "_Apply_URL" {
				continue
			}
			_, _ = o.repo.SaveApplicationAnswer(ctx, store.ApplicationAnswer{
				ApplicationID: app.ID,
				FieldLabel:    field,
				Value:         val,
				Origin:        "fact",
				ReadBackOK:    true,
			})
		}
		app.Status = store.StatusNeedsManual
		_ = o.repo.UpdateApplication(ctx, app)
		task, _ := o.repo.CreateManualTask(ctx, store.ManualTask{
			ApplicationID: app.ID,
			Reason:        "manual_apply_pack_ready",
			Prompt: fmt.Sprintf(
				"Manual Apply Required (%s). Open %s, paste from the prepared Answer Pack, and mark resolved once you receive confirmation.",
				dec.Reason, targetURL),
		})
		o.notifier.AlertManualTask(ctx, task)
		detail, err := o.repo.GetApplicationDetail(ctx, appID)
		detail.AnswerPack = pack
		return detail, err
	}

	// Assisted or Autonomous ATS flow -> transition to in_progress and fill fields
	app.Status = store.StatusInProgress
	_ = o.repo.UpdateApplication(ctx, app)
	_ = o.repo.AppendEvent(ctx, app.ID, "workflow_in_progress", dec)

	fillResp, browserUsed, fillErr := o.tryPythonBrowserFill(ctx, app, jp, dec.AllowedDomain)
	if fillErr != nil || !browserUsed {
		// Deterministic pre-flight QA check in Go when Python browser worker is not yet started:
		// verifies all standard ATS fields against verified facts and pauses cleanly in awaiting_approval or needs_manual!
		return o.runDeterministicPreflight(ctx, app, jp, dec, fillErr)
	}

	for _, f := range fillResp.FilledFields {
		_, _ = o.repo.SaveApplicationAnswer(ctx, store.ApplicationAnswer{
			ApplicationID: app.ID,
			FieldLabel:    f.Label,
			Value:         f.Value,
			Origin:        f.Origin,
			FactIDs:       f.FactIDs,
			ReadBackOK:    f.ReadBackOK,
		})
	}
	if len(fillResp.Checkpoint) > 0 {
		app.Checkpoint = fillResp.Checkpoint
	}

	switch fillResp.Status {
	case "needs_manual":
		app.Status = store.StatusNeedsManual
		_ = o.repo.UpdateApplication(ctx, app)
		task, _ := o.repo.CreateManualTask(ctx, store.ManualTask{
			ApplicationID: app.ID,
			Reason:        fillResp.ManualReason,
			Prompt:        fillResp.ManualPrompt,
		})
		o.notifier.AlertManualTask(ctx, task)
	case "filled_ready":
		if dec.EffectiveMode == "autonomous" && !o.cfg.Rules.Automation.DryRun {
			_ = o.repo.UpdateApplication(ctx, app)
			return o.executeSingleSubmit(ctx, app, jp, false)
		}
		app.Status = store.StatusAwaitingApproval
		_ = o.repo.UpdateApplication(ctx, app)
		_ = o.repo.AppendEvent(ctx, app.ID, "awaiting_user_approval", map[string]any{
			"dry_run": o.cfg.Rules.Automation.DryRun,
			"message": "Form filled and read-back verified. Review answers and click Approve to submit (or test dry-run).",
		})
	default:
		app.Status = store.StatusFailed
		_ = o.repo.UpdateApplication(ctx, app)
		_ = o.repo.RecordAdapterReview(ctx, app.ATSType, app.ID, false, true)
		_ = o.repo.AppendEvent(ctx, app.ID, "fill_failed", map[string]string{"error": fillResp.Error})
	}

	return o.repo.GetApplicationDetail(ctx, appID)
}

func (o *Orchestrator) runDeterministicPreflight(ctx context.Context, app store.Application, jp store.JobPosting, dec policy.Decision, pyErr error) (store.ApplicationDetail, error) {
	requiredFields := []string{"Full Name", "Email", "Phone", "Location", "Current Title", "Total Experience"}
	var missing []string
	for _, label := range requiredFields {
		ans := o.qa.Answer(ctx, app.CandidateID, label, jp.CompanyName)
		if !ans.CanAutoFill {
			missing = append(missing, fmt.Sprintf("%s (%s)", label, ans.EscalateReason))
			continue
		}
		_, _ = o.repo.SaveApplicationAnswer(ctx, store.ApplicationAnswer{
			ApplicationID: app.ID,
			FieldLabel:    label,
			Value:         ans.Value,
			Origin:        ans.Origin,
			FactIDs:       ans.FactIDs,
			ReadBackOK:    true,
		})
	}
	if len(missing) > 0 {
		app.Status = store.StatusNeedsManual
		_ = o.repo.UpdateApplication(ctx, app)
		task, _ := o.repo.CreateManualTask(ctx, store.ManualTask{
			ApplicationID: app.ID,
			Reason:        "missing_verified_fact",
			Prompt:        "Fill missing verified facts before applying: " + fmt.Sprintf("%v", missing),
		})
		o.notifier.AlertManualTask(ctx, task)
		return o.repo.GetApplicationDetail(ctx, app.ID)
	}

	app.Status = store.StatusAwaitingApproval
	_ = o.repo.UpdateApplication(ctx, app)
	note := "Pre-submit answers prepared from verified facts. Start Python browser worker (`python -m worker.server`) for live headed Playwright form fill, or review answers below."
	if pyErr != nil {
		note += " (Browser worker status: " + pyErr.Error() + ")"
	}
	_ = o.repo.AppendEvent(ctx, app.ID, "preflight_ready_awaiting_approval", map[string]string{"note": note, "mode": dec.EffectiveMode})
	detail, err := o.repo.GetApplicationDetail(ctx, app.ID)
	detail.AnswerPack = o.qa.BuildManualAnswerPack(ctx, app.CandidateID, jp)
	return detail, err
}

// ApproveAndSubmit executes Section 9.2 steps 8–10 when the user clicks Approve in Assisted mode.
func (o *Orchestrator) ApproveAndSubmit(ctx context.Context, appID int64) (store.ApplicationDetail, error) {
	app, err := o.repo.GetApplication(ctx, appID)
	if err != nil {
		return store.ApplicationDetail{}, err
	}
	unlock := o.lockGroup(app.CandidateID, app.JobGroupID)
	defer unlock()

	app, err = o.repo.GetApplication(ctx, appID)
	if err != nil {
		return store.ApplicationDetail{}, err
	}
	if app.Status != store.StatusAwaitingApproval {
		return store.ApplicationDetail{}, fmt.Errorf("application %d is in '%s', expected 'awaiting_approval'", appID, app.Status)
	}
	jp, err := o.repo.GetJobPosting(ctx, app.JobPostingID)
	if err != nil {
		return store.ApplicationDetail{}, err
	}
	return o.executeSingleSubmit(ctx, app, jp, true)
}

func (o *Orchestrator) executeSingleSubmit(ctx context.Context, app store.Application, jp store.JobPosting, humanApproved bool) (store.ApplicationDetail, error) {
	targetURL := jp.ApplyURL
	if targetURL == "" {
		targetURL = jp.PostingURL
	}

	// Pre-submit review (Section 9.2 #7): verify every recorded answer passed read_back_ok
	answers, _ := o.repo.ListApplicationAnswers(ctx, app.ID)
	for _, a := range answers {
		if !a.ReadBackOK {
			return store.ApplicationDetail{}, fmt.Errorf("pre-submit check failed: field '%s' did not pass read-back verification", a.FieldLabel)
		}
	}

	// Mint Policy Engine SubmitToken BEFORE writing submit_intent_at (fails safely in dry_run or paused state!)
	tok, err := o.policy.IssueSubmitToken(ctx, app, targetURL, humanApproved)
	if err != nil {
		_ = o.repo.AppendEvent(ctx, app.ID, "submit_blocked_by_policy", map[string]string{"reason": err.Error()})
		return store.ApplicationDetail{}, err
	}

	// Section 9.2 #9: "Write submit_intent to the database, then click Submit ONCE."
	now := time.Now().UTC()
	app.SubmitIntentAt = &now
	app.Status = store.StatusSubmitting
	if err := o.repo.UpdateApplication(ctx, app); err != nil {
		return store.ApplicationDetail{}, err
	}
	_ = o.repo.AppendEvent(ctx, app.ID, "submit_intent_recorded", map[string]any{"submit_intent_at": now})

	// Click Submit ONCE via Python Browser Worker (NO automatic retries allowed — Section 14!)
	subResp, subErr := o.callPythonSubmitOnce(ctx, BrowserSubmitRequest{
		ApplicationID: app.ID,
		ATSType:       app.ATSType,
		ApplyURL:      targetURL,
		SubmitToken:   tok,
	})
	if subErr != nil {
		// Section 14: "Crash after submit_intent -> Never resubmit. Verify through portal and email."
		app.Status = store.StatusUnconfirmed
		_ = o.repo.UpdateApplication(ctx, app)
		_ = o.repo.AppendEvent(ctx, app.ID, "submit_outcome_unconfirmed", map[string]string{
			"error": subErr.Error(),
			"rule":  "submit_intent recorded; moved to unconfirmed without retry; watching email for 48h",
		})
		return o.repo.GetApplicationDetail(ctx, app.ID)
	}

	if subResp.PortalListed {
		_, _ = o.repo.AddEvidence(ctx, store.Evidence{
			ApplicationID: app.ID,
			Kind:          "portal_listing",
			Strength:      "strong",
			ArtifactPath:  subResp.ScreenshotArtifact,
		})
	}
	if subResp.ConfirmationPage {
		_, _ = o.repo.AddEvidence(ctx, store.Evidence{
			ApplicationID: app.ID,
			Kind:          "confirmation_page",
			Strength:      "weak",
			ArtifactPath:  subResp.ScreenshotArtifact,
		})
	}
	if subResp.SubmitHTTP2xx {
		_, _ = o.repo.AddEvidence(ctx, store.Evidence{
			ApplicationID: app.ID,
			Kind:          "submit_http_2xx",
			Strength:      "weak",
		})
	}

	evs, _ := o.repo.ListEvidence(ctx, app.ID)
	if EvaluateEvidenceStrength(evs) {
		appliedNow := time.Now().UTC()
		app.Status = store.StatusApplied
		app.AppliedAt = &appliedNow
		_ = o.repo.UpdateApplication(ctx, app)
		_ = o.repo.RecordAdapterReview(ctx, app.ATSType, app.ID, false, false)
		_ = o.repo.AppendEvent(ctx, app.ID, "verified_applied", map[string]any{"evidence_count": len(evs)})
	} else {
		// Section 9.3: "Applied requires strong evidence. Otherwise the record is Unconfirmed"
		app.Status = store.StatusUnconfirmed
		_ = o.repo.UpdateApplication(ctx, app)
		_ = o.repo.AppendEvent(ctx, app.ID, "weak_evidence_marked_unconfirmed", map[string]any{
			"evidence_count": len(evs),
			"next_step":      "watching Gmail for confirmation email for 48h before escalating to manual",
		})
	}
	return o.repo.GetApplicationDetail(ctx, app.ID)
}

func (o *Orchestrator) Cancel(ctx context.Context, appID int64) error {
	app, err := o.repo.GetApplication(ctx, appID)
	if err != nil {
		return err
	}
	if app.Status == store.StatusApplied {
		return errors.New("cannot cancel an already verified applied application")
	}
	app.Status = store.StatusFailed
	if err := o.repo.UpdateApplication(ctx, app); err != nil {
		return err
	}
	return o.repo.AppendEvent(ctx, appID, "cancelled_by_user", nil)
}

func (o *Orchestrator) tryPythonBrowserFill(ctx context.Context, app store.Application, jp store.JobPosting, allowedDomain string) (BrowserFillResponse, bool, error) {
	if o.cfg.Env.PythonWorkerURL == "" {
		return BrowserFillResponse{}, false, errors.New("PYTHON_WORKER_URL not configured")
	}
	factsList, _ := o.repo.ListFacts(ctx, app.CandidateID)
	factMap := make(map[string]string, len(factsList))
	for _, f := range factsList {
		if f.Verified {
			var s string
			if json.Unmarshal(f.Value, &s) == nil {
				factMap[f.Key] = s
			} else {
				factMap[f.Key] = string(f.Value)
			}
		}
	}
	targetURL := jp.ApplyURL
	if targetURL == "" {
		targetURL = jp.PostingURL
	}
	reqPayload := BrowserFillRequest{
		ApplicationID: app.ID,
		ATSType:       app.ATSType,
		ApplyURL:      targetURL,
		AllowedDomain: allowedDomain,
		CompanyName:   jp.CompanyName,
		JobTitle:      jp.Title,
		ResumePath:    o.cfg.Profile.Candidate.DefaultResume.FilePath,
		Facts:         factMap,
		DryRun:        o.cfg.Rules.Automation.DryRun,
	}
	b, _ := json.Marshal(reqPayload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.cfg.Env.PythonWorkerURL+"/activities/fill", bytes.NewReader(b))
	if err != nil {
		return BrowserFillResponse{}, false, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := o.client.Do(req)
	if err != nil {
		return BrowserFillResponse{}, false, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return BrowserFillResponse{}, true, fmt.Errorf("python worker HTTP %d: %s", resp.StatusCode, string(body))
	}
	var out BrowserFillResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return BrowserFillResponse{}, true, err
	}
	return out, true, nil
}

func (o *Orchestrator) callPythonSubmitOnce(ctx context.Context, payload BrowserSubmitRequest) (BrowserSubmitResponse, error) {
	b, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.cfg.Env.PythonWorkerURL+"/activities/submit", bytes.NewReader(b))
	if err != nil {
		return BrowserSubmitResponse{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := o.client.Do(req)
	if err != nil {
		return BrowserSubmitResponse{}, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return BrowserSubmitResponse{}, fmt.Errorf("python submit activity HTTP %d: %s", resp.StatusCode, string(body))
	}
	var out BrowserSubmitResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return BrowserSubmitResponse{}, err
	}
	if out.Error != "" {
		return out, errors.New(out.Error)
	}
	return out, nil
}
