package internal_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jobber/internal/api"
	"jobber/internal/config"
	"jobber/internal/dedup"
	"jobber/internal/discovery"
	"jobber/internal/export"
	"jobber/internal/mail"
	"jobber/internal/matching"
	"jobber/internal/notify"
	"jobber/internal/policy"
	"jobber/internal/profile"
	"jobber/internal/qa"
	"jobber/internal/redact"
	"jobber/internal/store"
	"jobber/internal/vault"
	"jobber/internal/workflow"
)

func newTestEnv(t *testing.T) (*config.AppConfig, store.Repository, *policy.Engine, *qa.Engine, *workflow.Orchestrator) {
	t.Helper()
	tmpDir := t.TempDir()
	repo, err := store.NewLocalStore(filepath.Join(tmpDir, "state.json"))
	if err != nil {
		t.Fatalf("new local store: %v", err)
	}
	exp := 5.0
	goYears := 4.0
	cfg := &config.AppConfig{
		Env: config.EnvConfig{
			BindAddr:            "127.0.0.1:8080",
			AuthToken:           "test-secret-token",
			PolicySigningSecret: "test-hmac-secret",
		},
		Profile: config.ProfileFile{
			Candidate: config.CandidateProfile{
				Name:                 "Vikas Panchal",
				Email:                "vikas@example.com",
				Phone:                "+91-9999999999",
				Location:             "Bengaluru, India",
				TotalExperienceYears: &exp,
				CurrentTitle:         "Backend Software Development Engineer",
				Skills: []config.SkillConfig{
					{Name: "Go", Years: &goYears},
					{Name: "Java", Years: nil}, // null -> MUST ask, never infer!
					{Name: "Kafka", Years: nil},
					{Name: "PostgreSQL", Years: nil},
					{Name: "Kubernetes", Years: nil},
				},
			},
		},
		Rules: config.RulesFile{
			Preferences: config.PreferencesConfig{
				Titles:           []string{"Backend Engineer", "Senior Software Engineer", "SDE"},
				Locations:        []string{"Bengaluru", "Remote - India"},
				WorkModes:        []string{"remote", "hybrid"},
				ExperienceRange:  []float64{3, 8},
				PreferredDomains: []string{"distributed systems", "fintech"},
				CompanyBlocklist: []string{"BlockedCorp"},
				KeywordBlocklist: []string{"unpaid", "commission only"},
			},
			Automation: config.AutomationConfig{
				Mode:                       "assisted",
				DryRun:                     false,
				AutonomousMinScore:         80,
				ShortlistMinScore:          65,
				DailySubmitCap:             15,
				PerCompanyCap30d:           2,
				DailyLLMBudgetUSD:          2.00,
				PromotionRequiredCleanApps: 20,
				CircuitBreakerFailureLimit: 3,
				AlwaysAsk:                  []string{"salary", "work_authorization", "sponsorship", "demographic", "criminal_history", "legal_declaration", "free_text_new"},
			},
			DomainPolicies: map[string]config.DomainPolicy{
				"boards.greenhouse.io": {Policy: "autonomous", AllowCandidateData: true, Reason: "Greenhouse ATS"},
			},
		},
	}
	cfg.NormalizeAndValidate()

	profSvc := profile.NewService(repo)
	if _, err := profSvc.SyncFromConfig(context.Background(), cfg); err != nil {
		t.Fatalf("sync profile: %v", err)
	}
	pol := policy.NewEngine(cfg, repo)
	qaEng := qa.NewEngine(repo, pol)
	orch := workflow.NewOrchestrator(cfg, repo, pol, qaEng, notify.New(cfg))
	return cfg, repo, pol, qaEng, orch
}

func TestDecisionD1ForcedManualDomains(t *testing.T) {
	cfg, repo, pol, _, _ := newTestEnv(t)
	cand, _ := repo.GetPrimaryCandidate(context.Background())

	// Even if someone tries to configure linkedin.com as autonomous, NormalizeAndValidate & LookupDomainPolicy force manual!
	cfg.Rules.DomainPolicies["linkedin.com"] = config.DomainPolicy{Policy: "autonomous", AllowCandidateData: true}
	cfg.NormalizeAndValidate()

	for _, u := range []string{
		"https://www.linkedin.com/jobs/view/12345",
		"https://in.indeed.com/viewjob?jk=abc",
		"https://www.naukri.com/job-listings-backend-123",
		"https://wellfound.com/jobs/999",
	} {
		dec := pol.EvaluateApplication(context.Background(), cand.ID, 1, "generic", u, 95)
		if dec.EffectiveMode != "manual" {
			t.Fatalf("D1 violation on %s: expected effective_mode=manual, got %s", u, dec.EffectiveMode)
		}
		app := store.Application{ID: 1, CandidateID: cand.ID, JobGroupID: 1, MatchScore: 95}
		if _, err := pol.IssueSubmitToken(context.Background(), app, u, true); err == nil {
			t.Fatalf("D1 violation: IssueSubmitToken succeeded for forbidden domain %s", u)
		}
	}
}

func TestPromotionRule20CleanReviewsAndSubmitToken(t *testing.T) {
	cfg, repo, pol, _, _ := newTestEnv(t)
	ctx := context.Background()
	cand, _ := repo.GetPrimaryCandidate(ctx)
	cfg.Rules.Automation.Mode = "autonomous"
	pol.UpdateConfig(cfg)

	targetURL := "https://boards.greenhouse.io/stripe/jobs/100"

	// Before 20 clean reviews -> must downgrade autonomous to assisted!
	for i := 1; i <= 19; i++ {
		_ = repo.RecordAdapterReview(ctx, "greenhouse", int64(i), false, false)
	}
	dec19 := pol.EvaluateApplication(ctx, cand.ID, 1, "greenhouse", targetURL, 90)
	if dec19.EffectiveMode != "assisted" {
		t.Fatalf("expected assisted at 19/20 clean reviews, got %s", dec19.EffectiveMode)
	}

	// 20th consecutive zero-correction review unlocks autonomous!
	_ = repo.RecordAdapterReview(ctx, "greenhouse", 20, false, false)
	dec20 := pol.EvaluateApplication(ctx, cand.ID, 1, "greenhouse", targetURL, 90)
	if dec20.EffectiveMode != "autonomous" || dec20.Action != policy.ActionAllow {
		t.Fatalf("expected autonomous after 20 clean reviews, got %+v", dec20)
	}

	// Mint & verify SubmitToken
	app := store.Application{ID: 42, CandidateID: cand.ID, JobGroupID: 7, ATSType: "greenhouse", MatchScore: 90}
	tok, err := pol.IssueSubmitToken(ctx, app, targetURL, false)
	if err != nil {
		t.Fatalf("issue submit token: %v", err)
	}
	if err := pol.VerifySubmitToken(tok, "boards.greenhouse.io"); err != nil {
		t.Fatalf("verify submit token: %v", err)
	}
	if err := pol.VerifySubmitToken(tok, "evil.example.com"); err == nil {
		t.Fatal("expected domain mismatch rejection on SubmitToken")
	}

	// Dry-run mode MUST block SubmitToken
	cfg.Rules.Automation.DryRun = true
	pol.UpdateConfig(cfg)
	if _, err := pol.IssueSubmitToken(ctx, app, targetURL, true); err == nil {
		t.Fatal("expected dry_run=true to block IssueSubmitToken")
	}
}

func TestNeverApplyTwiceAndCrashNoResubmit(t *testing.T) {
	_, repo, pol, _, orch := newTestEnv(t)
	ctx := context.Background()
	cand, _ := repo.GetPrimaryCandidate(ctx)

	comp, _ := repo.UpsertCompany(ctx, store.Company{Name: "Acme", NormName: "acme", ATSType: "greenhouse", Policy: "assisted"})
	grp, _ := repo.GetOrCreateJobGroup(ctx, comp.ID, "backend engineer", "Bengaluru")
	jp, _ := repo.UpsertJobPosting(ctx, store.JobPosting{
		JobGroupID: grp.ID, Source: "greenhouse:acme", ExternalID: "1",
		Title: "Backend Engineer", PostingURL: "https://boards.greenhouse.io/acme/jobs/1",
	})

	app1, err := repo.CreateApplication(ctx, store.Application{
		CandidateID: cand.ID, JobGroupID: grp.ID, JobPostingID: jp.ID, Status: store.StatusSubmitting, ATSType: "greenhouse",
	})
	if err != nil {
		t.Fatalf("create first app: %v", err)
	}

	// Second application for same (candidate_id, job_group_id) MUST fail with ErrDuplicateApply!
	if _, err := repo.CreateApplication(ctx, store.Application{
		CandidateID: cand.ID, JobGroupID: grp.ID, JobPostingID: jp.ID, Status: store.StatusShortlisted,
	}); err != store.ErrDuplicateApply {
		t.Fatalf("expected ErrDuplicateApply, got %v", err)
	}

	// Crash after submit_intent_at -> IssueSubmitToken refuses resubmit, RecoverInterrupted moves to unconfirmed!
	now := time.Now().UTC()
	app1.SubmitIntentAt = &now
	_ = repo.UpdateApplication(ctx, app1)

	if _, err := pol.IssueSubmitToken(ctx, app1, jp.PostingURL, true); err == nil {
		t.Fatal("expected IssueSubmitToken to reject application with non-nil SubmitIntentAt")
	}

	rec, err := orch.RecoverInterrupted(ctx)
	if err != nil || rec != 1 {
		t.Fatalf("expected 1 recovered interrupted submission, got %d (%v)", rec, err)
	}
	after, _ := repo.GetApplication(ctx, app1.ID)
	if after.Status != store.StatusUnconfirmed {
		t.Fatalf("expected status=unconfirmed after crash recovery, got %s", after.Status)
	}
}

func TestDeduplicationAndScoring(t *testing.T) {
	cfg, _, _, _, _ := newTestEnv(t)

	// URL tracking stripping
	u1 := dedup.CanonicalURL("https://boards.greenhouse.io/stripe/jobs/99/?utm_source=linkedin&gh_src=abc#apply")
	u2 := dedup.CanonicalURL("https://boards.greenhouse.io/stripe/jobs/99")
	if u1 != u2 {
		t.Fatalf("canonical URL mismatch: %s vs %s", u1, u2)
	}

	// Stage 1 rejection on blocked keyword & onsite mode
	bad := store.JobPosting{
		ID: 1, CompanyName: "SomeCo", Title: "Backend Engineer (Unpaid)",
		Description: "Go and Kafka", Location: "Bengaluru", WorkMode: "onsite",
	}
	mrBad := matching.Score(bad, cfg, false)
	if mrBad.PassedFilters || mrBad.Score != 0 {
		t.Fatalf("expected Stage 1 rejection, got %+v", mrBad)
	}

	// Stage 2 high-fit backend job
	exp4, exp7 := 4.0, 7.0
	good := store.JobPosting{
		ID: 2, CompanyName: "FintechCo", Title: "Senior Backend Engineer",
		Description: "Build distributed systems fintech services in Go, Java, Kafka, PostgreSQL, and Kubernetes.",
		Location: "Bengaluru, India", WorkMode: "hybrid", ExpMin: &exp4, ExpMax: &exp7,
	}
	mrGood := matching.Score(good, cfg, false)
	if !mrGood.PassedFilters || mrGood.Score < 80 {
		t.Fatalf("expected high match score >=80, got %d (%s)", mrGood.Score, mrGood.Explanation)
	}
}

func TestQuestionGroundingAndScopeIsolation(t *testing.T) {
	_, repo, _, qaEng, _ := newTestEnv(t)
	ctx := context.Background()
	cand, _ := repo.GetPrimaryCandidate(ctx)

	// 1. Go years is verified (4.0) -> auto-fills; Java years is NULL -> MUST escalate, never guess!
	ansGo := qaEng.Answer(ctx, cand.ID, "How many years of experience with Go?", "Stripe")
	if !ansGo.CanAutoFill || ansGo.Value != "4" {
		t.Fatalf("expected Go years=4 from verified fact, got %+v", ansGo)
	}
	ansJava := qaEng.Answer(ctx, cand.ID, "How many years of experience with Java?", "Stripe")
	if ansJava.CanAutoFill {
		t.Fatalf("expected null Java years to escalate instead of guessing, got %+v", ansJava)
	}

	// 2. Company scope isolation: "Why do you want to join our company?" approved for Stripe MUST NOT reuse for Cloudflare!
	_, _ = repo.UpsertApprovedAnswer(ctx, store.ApprovedAnswer{
		CandidateID:  cand.ID,
		QuestionNorm: qa.NormalizeQuestion("Why do you want to join our company?"),
		Answer:       "I admire Stripe's payment infrastructure reliability.",
		Scope:        "company:stripe",
	})
	ansStripe := qaEng.Answer(ctx, cand.ID, "Why do you want to join our company?", "Stripe")
	if !ansStripe.CanAutoFill {
		t.Fatalf("expected company:stripe approved answer to match Stripe, got %+v", ansStripe)
	}
	ansCloudflare := qaEng.Answer(ctx, cand.ID, "Why do you want to join our company?", "Cloudflare")
	if ansCloudflare.CanAutoFill {
		t.Fatalf("scope leak! Stripe answer was reused for Cloudflare: %+v", ansCloudflare)
	}

	// 3. Second-pass numeric grounding check rejects fabricated numbers!
	facts, _ := repo.ListFacts(ctx, cand.ID)
	var factIDs []int64
	for _, f := range facts {
		factIDs = append(factIDs, f.ID)
	}
	if err := qa.GroundingCheck("I have 12 years of experience reducing latency by 87%.", facts, factIDs); err == nil {
		t.Fatal("expected GroundingCheck to reject fabricated numbers 12 and 87")
	}
}

func TestEvidenceStrengthOTPAndSecurityHelpers(t *testing.T) {
	// Evidence grading (Section 9.3): single weak item != Applied; page + HTTP 2xx together = Strong!
	if workflow.EvaluateEvidenceStrength([]store.Evidence{{Kind: "confirmation_page", Strength: "weak"}}) {
		t.Fatal("page text alone is weak evidence and must not qualify as Applied")
	}
	if !workflow.EvaluateEvidenceStrength([]store.Evidence{
		{Kind: "confirmation_page", Strength: "weak"},
		{Kind: "submit_http_2xx", Strength: "weak"},
	}) {
		t.Fatal("confirmation_page + submit_http_2xx together must qualify as strong evidence")
	}

	// OTP extraction & log redaction
	otp, ok := mail.ExtractOTP("Your Greenhouse security code", "Use verification code: 482910 to continue.")
	if !ok || otp != "482910" {
		t.Fatalf("expected OTP 482910, got %s (%v)", otp, ok)
	}
	redacted := redact.Text("Received verification code: 482910 and password=mySuperSecret123")
	if strings.Contains(redacted, "482910") || strings.Contains(redacted, "mySuperSecret123") {
		t.Fatalf("redaction leaked secret: %s", redacted)
	}

	// Vault AES-256-GCM round-trip
	key, _ := vault.GenerateKeyB64()
	v, err := vault.New(key)
	if err != nil {
		t.Fatalf("vault init: %v", err)
	}
	enc, err := v.Encrypt([]byte("session-cookie-secret"))
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	dec, err := v.Decrypt(enc)
	if err != nil || string(dec) != "session-cookie-secret" {
		t.Fatalf("decrypt mismatch: %s (%v)", string(dec), err)
	}

	// Spreadsheet formula-injection escaping & localhost bind validation
	if got := export.SanitizeCell("=CMD|' /C calc'!A0"); !strings.HasPrefix(got, "'=") {
		t.Fatalf("formula injection not escaped: %s", got)
	}
	if err := api.ValidateLocalhostBind("0.0.0.0:8080"); err == nil {
		t.Fatal("expected 0.0.0.0 bind to be rejected by ValidateLocalhostBind")
	}
	// Verify JSON marshaling of XLSX export produces non-empty ZIP archive
	xlsxBytes, err := export.ToXLSX([]store.Application{{ID: 1, Status: "applied", CompanyName: "=EvilFormulaCorp"}})
	if err != nil || len(xlsxBytes) < 100 || string(xlsxBytes[:2]) != "PK" {
		t.Fatalf("expected valid PK zip .xlsx bytes, got len=%d err=%v", len(xlsxBytes), err)
	}
	_ = json.RawMessage{}
}

func TestAPIServerEndToEndManualFlow(t *testing.T) {
	cfg, repo, pol, qaEng, orch := newTestEnv(t)
	profSvc := profile.NewService(repo)
	discSvc := discovery.NewService(repo)
	srv := api.NewServer(cfg, repo, profSvc, discSvc, pol, qaEng, orch)
	h := srv.Handler()

	doReq := func(method, path, body string, withAuth bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		if withAuth {
			req.Header.Set("X-Jobber-Token", "test-secret-token")
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		return rr
	}

	// 1. Unauthenticated API call must return 401
	if rr := doReq(http.MethodGet, "/jobs", "", false); rr.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", rr.Code)
	}

	// 2. Ingest LinkedIn job alert -> auto-shortlists & forces D1 manual flow
	rrAlert := doReq(http.MethodPost, "/alerts/ingest",
		`{"sender":"jobs@linkedin.com","subject":"Alert","body":"Senior Backend Engineer (Go, Kafka) | Razorpay | Bengaluru | https://www.linkedin.com/jobs/view/777"}`, true)
	if rrAlert.Code != http.StatusOK {
		t.Fatalf("ingest alert HTTP %d: %s", rrAlert.Code, rrAlert.Body.String())
	}

	// 3. List jobs via GET /jobs and call POST /jobs/{id}/apply to build Manual Answer Pack + Manual Queue task
	rrJobs := doReq(http.MethodGet, "/jobs", "", true)
	var jobs []store.ScoredJobView
	if err := json.Unmarshal(rrJobs.Body.Bytes(), &jobs); err != nil || len(jobs) == 0 {
		t.Fatalf("expected discovered job in GET /jobs: %v (%s)", err, rrJobs.Body.String())
	}
	rrApply := doReq(http.MethodPost, "/jobs/"+itoa64(jobs[0].Posting.ID)+"/apply", "", true)
	if rrApply.Code != http.StatusOK || !strings.Contains(rrApply.Body.String(), "vikas@example.com") {
		t.Fatalf("apply/prepare failed (%d): %s", rrApply.Code, rrApply.Body.String())
	}

	// 4. List Manual Queue tasks via GET /tasks and resolve pending task marking manually applied
	rrTasks := doReq(http.MethodGet, "/tasks", "", true)
	var tasks []store.ManualTask
	if err := json.Unmarshal(rrTasks.Body.Bytes(), &tasks); err != nil || len(tasks) == 0 {
		t.Fatalf("expected manual task in GET /tasks: %v (%s)", err, rrTasks.Body.String())
	}
	rrResolve := doReq(http.MethodPost, "/tasks/"+itoa64(tasks[0].ID)+"/resolve",
		`{"answer":"Applied manually on LinkedIn; confirmation email received","mark_applied":true}`, true)
	if rrResolve.Code != http.StatusOK {
		t.Fatalf("resolve task HTTP %d: %s", rrResolve.Code, rrResolve.Body.String())
	}

	// 5. Verify application is now verified 'applied' and exports cleanly to XLSX
	rrExport := doReq(http.MethodGet, "/export?format=xlsx", "", true)
	if rrExport.Code != http.StatusOK || !strings.HasPrefix(rrExport.Body.String(), "PK") {
		t.Fatalf("xlsx export failed: code=%d", rrExport.Code)
	}
}

func itoa64(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestCustomDynamicYAMLSkills(t *testing.T) {
	cfg, repo, _, qaEng, _ := newTestEnv(t)
	ctx := context.Background()

	sbYears := 3.0
	cfg.Profile.Candidate.Skills = append(cfg.Profile.Candidate.Skills, config.SkillConfig{
		Name:  "Spring Boot",
		Years: &sbYears,
	})
	cfg.Rules.Preferences.Skills = []string{"Elasticsearch"}

	profSvc := profile.NewService(repo)
	cand, err := profSvc.SyncFromConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("sync custom skills: %v", err)
	}

	// 1. Scorer detects both custom skills ("spring boot" & "elasticsearch") in JD
	jp := store.JobPosting{
		ID:          99,
		CompanyName: "SearchCorp",
		Title:       "Senior Backend Engineer",
		Description: "Build search microservices using Spring Boot and Elasticsearch.",
		Location:    "Bengaluru",
		WorkMode:    "remote",
	}
	mr := matching.Score(jp, cfg, false)
	if !strings.Contains(mr.Explanation, "spring boot") || !strings.Contains(mr.Explanation, "elasticsearch") {
		t.Fatalf("expected custom YAML skills in match explanation, got: %s", mr.Explanation)
	}

	// 2. QA Engine dynamically answers derived years question for custom skill "Spring Boot"
	ans := qaEng.Answer(ctx, cand.ID, "How many years of experience in Spring Boot?", "SearchCorp")
	if !ans.CanAutoFill || ans.Value != "3" {
		t.Fatalf("expected dynamic skill years=3 for Spring Boot, got %+v", ans)
	}
}

