package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

var (
	ErrNotFound         = errors.New("record not found")
	ErrDuplicateApply   = errors.New("duplicate application blocked: unique (candidate_id, job_group_id) constraint")
	ErrInvalidStateMove = errors.New("invalid application state transition")
)

// Application statuses matching Section 9.1 & Section 11 CHECK constraint verbatim.
const (
	StatusDiscovered       = "discovered"
	StatusShortlisted      = "shortlisted"
	StatusReady            = "ready"
	StatusInProgress       = "in_progress"
	StatusAwaitingApproval = "awaiting_approval"
	StatusNeedsManual      = "needs_manual"
	StatusSubmitting       = "submitting"
	StatusUnconfirmed      = "unconfirmed"
	StatusApplied          = "applied"
	StatusFailed           = "failed"
	StatusRejected         = "rejected"
	StatusInterview        = "interview"
)

type Candidate struct {
	ID        int64           `json:"id"`
	FullName  string          `json:"full_name"`
	Config    json.RawMessage `json:"config"`
	CreatedAt time.Time       `json:"created_at"`
}

type CandidateFact struct {
	ID          int64           `json:"id"`
	CandidateID int64           `json:"candidate_id"`
	Key         string          `json:"key"`
	Value       json.RawMessage `json:"value"`
	Source      string          `json:"source"` // "resume" | "user"
	Verified    bool            `json:"verified"`
	UpdatedAt   time.Time       `json:"updated_at"`
}

type Resume struct {
	ID          int64     `json:"id"`
	CandidateID int64     `json:"candidate_id"`
	Label       string    `json:"label"`
	FilePath    string    `json:"file_path"`
	SHA256      string    `json:"sha256"`
	CreatedAt   time.Time `json:"created_at"`
}

type Company struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	NormName   string `json:"norm_name"`
	ATSType    string `json:"ats_type"`
	BoardToken string `json:"board_token"`
	Policy     string `json:"policy"` // manual | assisted | autonomous | blocked
}

type JobGroup struct {
	ID        int64  `json:"id"`
	CompanyID int64  `json:"company_id"`
	NormTitle string `json:"norm_title"`
	Location  string `json:"location"`
}

type JobPosting struct {
	ID           int64           `json:"id"`
	JobGroupID   int64           `json:"job_group_id"`
	CompanyName  string          `json:"company_name,omitempty"`
	CompanyPolicy string         `json:"company_policy,omitempty"`
	Source       string          `json:"source"`
	ExternalID   string          `json:"external_id"`
	Title        string          `json:"title"`
	Description  string          `json:"description"`
	DescHash     string          `json:"desc_hash"`
	PostingURL   string          `json:"posting_url"`
	ApplyURL     string          `json:"apply_url"`
	Location     string          `json:"location"`
	WorkMode     string          `json:"work_mode"`
	ExpMin       *float64        `json:"exp_min,omitempty"`
	ExpMax       *float64        `json:"exp_max,omitempty"`
	Salary       json.RawMessage `json:"salary,omitempty"`
	DiscoveredAt time.Time       `json:"discovered_at"`
	ClosedAt     *time.Time      `json:"closed_at,omitempty"`
}

type MatchResult struct {
	ID            int64           `json:"id"`
	CandidateID   int64           `json:"candidate_id"`
	JobPostingID  int64           `json:"job_posting_id"`
	Score         int             `json:"score"`
	PassedFilters bool            `json:"passed_filters"`
	Breakdown     json.RawMessage `json:"breakdown"`
	Explanation   string          `json:"explanation"`
	ScorerVersion string          `json:"scorer_version"`
	CreatedAt     time.Time       `json:"created_at"`
}

type ScoredJobView struct {
	Posting           JobPosting   `json:"posting"`
	Match             *MatchResult `json:"match,omitempty"`
	ApplicationID     *int64       `json:"application_id,omitempty"`
	ApplicationStatus string       `json:"application_status,omitempty"`
}

type Application struct {
	ID             int64           `json:"id"`
	CandidateID    int64           `json:"candidate_id"`
	JobGroupID     int64           `json:"job_group_id"`
	JobPostingID   int64           `json:"job_posting_id"`
	ResumeID       *int64          `json:"resume_id,omitempty"`
	Status         string          `json:"status"`
	ATSType        string          `json:"ats_type"`
	WorkflowID     string          `json:"workflow_id"`
	Checkpoint     json.RawMessage `json:"checkpoint,omitempty"`
	SubmitIntentAt *time.Time      `json:"submit_intent_at,omitempty"`
	AppliedAt      *time.Time      `json:"applied_at,omitempty"`
	CreatedAt      time.Time       `json:"created_at"`

	// Denormalized view fields for API/Dashboard/Export convenience
	CompanyName string `json:"company_name,omitempty"`
	JobTitle    string `json:"job_title,omitempty"`
	PostingURL  string `json:"posting_url,omitempty"`
	ApplyURL    string `json:"apply_url,omitempty"`
	Location    string `json:"location,omitempty"`
	MatchScore  int    `json:"match_score,omitempty"`
}

type ApprovedAnswer struct {
	ID           int64     `json:"id"`
	CandidateID  int64     `json:"candidate_id"`
	QuestionNorm string    `json:"question_norm"`
	Answer       string    `json:"answer"`
	Scope        string    `json:"scope"` // "global" | "company:<norm>" | "hash:<sha256>"
	FactIDs      []int64   `json:"fact_ids"`
	ApprovedAt   time.Time `json:"approved_at"`
}

type ApplicationAnswer struct {
	ID            int64   `json:"id"`
	ApplicationID int64   `json:"application_id"`
	FieldLabel    string  `json:"field_label"`
	Value         string  `json:"value"`
	Origin        string  `json:"origin"` // "fact" | "approved" | "generated" | "user"
	FactIDs       []int64 `json:"fact_ids"`
	ReadBackOK    bool    `json:"read_back_ok"`
}

type ApplicationEvent struct {
	ID            int64           `json:"id"`
	ApplicationID int64           `json:"application_id"`
	Type          string          `json:"type"`
	Detail        json.RawMessage `json:"detail,omitempty"`
	CreatedAt     time.Time       `json:"created_at"`
}

type Evidence struct {
	ID            int64     `json:"id"`
	ApplicationID int64     `json:"application_id"`
	Kind          string    `json:"kind"`     // portal_listing | confirmation_email | confirmation_page | submit_http_2xx | page_and_network
	Strength      string    `json:"strength"` // "weak" | "strong"
	ArtifactPath  string    `json:"artifact_path,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
}

type ManualTask struct {
	ID            int64           `json:"id"`
	ApplicationID int64           `json:"application_id"`
	CompanyName   string          `json:"company_name,omitempty"`
	JobTitle      string          `json:"job_title,omitempty"`
	PostingURL    string          `json:"posting_url,omitempty"`
	ApplyURL      string          `json:"apply_url,omitempty"`
	Reason        string          `json:"reason"` // manual_portal_d1 | captcha | mfa | unknown_question | sensitive_question | legal_declaration | unconfirmed_48h | validation_error
	Prompt        string          `json:"prompt"`
	Resolution    json.RawMessage `json:"resolution,omitempty"`
	CreatedAt     time.Time       `json:"created_at"`
	ResolvedAt    *time.Time      `json:"resolved_at,omitempty"`
}

type SiteAccount struct {
	ID          int64  `json:"id"`
	CandidateID int64  `json:"candidate_id"`
	Domain      string `json:"domain"`
	Username    string `json:"username"`
	SecretEnc   []byte `json:"secret_enc"`
	SessionEnc  []byte `json:"session_enc,omitempty"`
}

type AdapterReview struct {
	ID             int64     `json:"id"`
	ATSType        string    `json:"ats_type"`
	ApplicationID  int64     `json:"application_id"`
	HadCorrections bool      `json:"had_corrections"`
	Failed         bool      `json:"failed"`
	ReviewedAt     time.Time `json:"reviewed_at"`
}

type ApplicationDetail struct {
	Application Application         `json:"application"`
	Posting     JobPosting          `json:"posting"`
	Match       *MatchResult        `json:"match,omitempty"`
	Answers     []ApplicationAnswer `json:"answers"`
	Events      []ApplicationEvent  `json:"events"`
	Evidence    []Evidence          `json:"evidence"`
	ManualTasks []ManualTask        `json:"manual_tasks"`
	AnswerPack  map[string]string   `json:"answer_pack,omitempty"`
}

type JobFilter struct {
	MinScore int
	Status   string
	Source   string
}

type ApplicationFilter struct {
	From    *time.Time
	To      *time.Time
	Company string
}

type OverviewStats struct {
	TotalJobsDiscovered  int            `json:"total_jobs_discovered"`
	ShortlistedCount     int            `json:"shortlisted_count"`
	AppliedVerifiedCount int            `json:"applied_verified_count"`
	UnconfirmedCount     int            `json:"unconfirmed_count"`
	PendingManualTasks   int            `json:"pending_manual_tasks"`
	AwaitingApproval     int            `json:"awaiting_approval"`
	SubmitsToday         int            `json:"submits_today"`
	LLMSpendTodayUSD     float64        `json:"llm_spend_today_usd"`
	StatusCounts         map[string]int `json:"status_counts"`
	AdapterCleanStreaks  map[string]int `json:"adapter_clean_streaks"`
	SystemPaused         bool           `json:"system_paused"`
}

// Repository defines the persistence contract shared by LocalStore and PostgresStore.
type Repository interface {
	UpsertCandidate(ctx context.Context, fullName string, cfgJSON json.RawMessage) (Candidate, error)
	GetPrimaryCandidate(ctx context.Context) (Candidate, error)
	UpsertFact(ctx context.Context, candidateID int64, key string, value json.RawMessage, source string, verified bool) (CandidateFact, error)
	ListFacts(ctx context.Context, candidateID int64) ([]CandidateFact, error)
	UpsertResume(ctx context.Context, candidateID int64, label, filePath, sha256 string) (Resume, error)
	ListResumes(ctx context.Context, candidateID int64) ([]Resume, error)

	UpsertCompany(ctx context.Context, c Company) (Company, error)
	ListCompanies(ctx context.Context) ([]Company, error)
	GetOrCreateJobGroup(ctx context.Context, companyID int64, normTitle, location string) (JobGroup, error)
	ListJobGroupsByCompany(ctx context.Context, companyID int64) ([]JobGroup, error)

	UpsertJobPosting(ctx context.Context, p JobPosting) (JobPosting, error)
	GetJobPosting(ctx context.Context, id int64) (JobPosting, error)
	ListJobPostings(ctx context.Context) ([]JobPosting, error)
	MarkMissingPostingsClosed(ctx context.Context, source string, activeExternalIDs map[string]bool) (int, error)

	UpsertMatchResult(ctx context.Context, m MatchResult) (MatchResult, error)
	ListScoredJobs(ctx context.Context, candidateID int64, f JobFilter) ([]ScoredJobView, error)

	CreateApplication(ctx context.Context, app Application) (Application, error)
	GetApplication(ctx context.Context, id int64) (Application, error)
	GetApplicationByGroup(ctx context.Context, candidateID, jobGroupID int64) (*Application, error)
	UpdateApplication(ctx context.Context, app Application) error
	ListApplications(ctx context.Context, f ApplicationFilter) ([]Application, error)
	GetApplicationDetail(ctx context.Context, id int64) (ApplicationDetail, error)

	SaveApplicationAnswer(ctx context.Context, a ApplicationAnswer) (ApplicationAnswer, error)
	ListApplicationAnswers(ctx context.Context, appID int64) ([]ApplicationAnswer, error)
	UpsertApprovedAnswer(ctx context.Context, a ApprovedAnswer) (ApprovedAnswer, error)
	ListApprovedAnswers(ctx context.Context, candidateID int64) ([]ApprovedAnswer, error)

	AppendEvent(ctx context.Context, appID int64, eventType string, detail any) error
	AddEvidence(ctx context.Context, e Evidence) (Evidence, error)
	ListEvidence(ctx context.Context, appID int64) ([]Evidence, error)

	CreateManualTask(ctx context.Context, t ManualTask) (ManualTask, error)
	ListManualTasks(ctx context.Context, onlyPending bool) ([]ManualTask, error)
	ResolveManualTask(ctx context.Context, taskID int64, resolution json.RawMessage) (ManualTask, error)

	UpsertSiteAccount(ctx context.Context, acc SiteAccount) (SiteAccount, error)
	GetSiteAccount(ctx context.Context, candidateID int64, domain string) (*SiteAccount, error)

	RecordLLMUsage(ctx context.Context, provider, model, purpose string, tokensIn, tokensOut int, costUSD float64) error
	GetTodayLLMSpendUSD(ctx context.Context) (float64, error)
	CountTodaySubmits(ctx context.Context, candidateID int64) (int, error)
	CountCompanySubmits30d(ctx context.Context, candidateID, companyID int64) (int, error)

	RecordAdapterReview(ctx context.Context, atsType string, appID int64, hadCorrections, failed bool) error
	GetAdapterCleanStreak(ctx context.Context, atsType string) (cleanStreak int, recentFailures int, err error)

	GetOverviewStats(ctx context.Context, candidateID int64, paused bool) (OverviewStats, error)
	WipeAll(ctx context.Context) error
	Close() error
}
