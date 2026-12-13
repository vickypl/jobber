package store

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type localDB struct {
	NextID             int64               `json:"next_id"`
	Candidates         []Candidate         `json:"candidates"`
	Facts              []CandidateFact     `json:"facts"`
	Resumes            []Resume            `json:"resumes"`
	Companies          []Company           `json:"companies"`
	JobGroups          []JobGroup          `json:"job_groups"`
	JobPostings        []JobPosting        `json:"job_postings"`
	MatchResults       []MatchResult       `json:"match_results"`
	Applications       []Application       `json:"applications"`
	ApprovedAnswers    []ApprovedAnswer    `json:"approved_answers"`
	ApplicationAnswers []ApplicationAnswer `json:"application_answers"`
	ApplicationEvents  []ApplicationEvent  `json:"application_events"`
	Evidence           []Evidence          `json:"evidence"`
	ManualTasks        []ManualTask        `json:"manual_tasks"`
	SiteAccounts       []SiteAccount       `json:"site_accounts"`
	AdapterReviews     []AdapterReview     `json:"adapter_reviews"`
	LLMUsage           []llmUsageEntry     `json:"llm_usage"`
}

type llmUsageEntry struct {
	Date      string    `json:"date"`
	Provider  string    `json:"provider"`
	Model     string    `json:"model"`
	Purpose   string    `json:"purpose"`
	TokensIn  int       `json:"tokens_in"`
	TokensOut int       `json:"tokens_out"`
	CostUSD   float64   `json:"cost_usd"`
	CreatedAt time.Time `json:"created_at"`
}

// LocalStore provides zero-Docker atomic JSON persistence implementing the exact same Repository contract
// and uniqueness constraints (e.g. unique (candidate_id, job_group_id)) as PostgreSQL.
type LocalStore struct {
	mu   sync.RWMutex
	path string
	db   localDB
}

func NewLocalStore(path string) (*LocalStore, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("create local store dir: %w", err)
	}
	s := &LocalStore{
		path: path,
		db:   localDB{NextID: 1},
	}
	if b, err := os.ReadFile(path); err == nil && len(b) > 0 {
		if err := json.Unmarshal(b, &s.db); err != nil {
			return nil, fmt.Errorf("corrupt local state file %s: %w", path, err)
		}
		if s.db.NextID < 1 {
			s.db.NextID = 1000
		}
	}
	return s, nil
}

func (s *LocalStore) nextID() int64 {
	id := s.db.NextID
	s.db.NextID++
	return id
}

func (s *LocalStore) persistLocked() error {
	b, err := json.MarshalIndent(s.db, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

func (s *LocalStore) UpsertCandidate(_ context.Context, fullName string, cfgJSON json.RawMessage) (Candidate, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.db.Candidates) > 0 {
		s.db.Candidates[0].FullName = fullName
		s.db.Candidates[0].Config = cfgJSON
		return s.db.Candidates[0], s.persistLocked()
	}
	c := Candidate{
		ID:        s.nextID(),
		FullName:  fullName,
		Config:    cfgJSON,
		CreatedAt: time.Now().UTC(),
	}
	s.db.Candidates = append(s.db.Candidates, c)
	return c, s.persistLocked()
}

func (s *LocalStore) GetPrimaryCandidate(_ context.Context) (Candidate, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.db.Candidates) == 0 {
		return Candidate{}, ErrNotFound
	}
	return s.db.Candidates[0], nil
}

func (s *LocalStore) UpsertFact(_ context.Context, candidateID int64, key string, value json.RawMessage, source string, verified bool) (CandidateFact, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.db.Facts {
		if s.db.Facts[i].CandidateID == candidateID && s.db.Facts[i].Key == key {
			// User verified facts take precedence over unverified resume extractions (Section 1.1 F1)
			if s.db.Facts[i].Source == "user" && s.db.Facts[i].Verified && source == "resume" {
				return s.db.Facts[i], nil
			}
			s.db.Facts[i].Value = value
			s.db.Facts[i].Source = source
			s.db.Facts[i].Verified = verified
			s.db.Facts[i].UpdatedAt = time.Now().UTC()
			return s.db.Facts[i], s.persistLocked()
		}
	}
	f := CandidateFact{
		ID:          s.nextID(),
		CandidateID: candidateID,
		Key:         key,
		Value:       value,
		Source:      source,
		Verified:    verified,
		UpdatedAt:   time.Now().UTC(),
	}
	s.db.Facts = append(s.db.Facts, f)
	return f, s.persistLocked()
}

func (s *LocalStore) ListFacts(_ context.Context, candidateID int64) ([]CandidateFact, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []CandidateFact
	for _, f := range s.db.Facts {
		if f.CandidateID == candidateID {
			out = append(out, f)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, nil
}

func (s *LocalStore) UpsertResume(_ context.Context, candidateID int64, label, filePath, sha256 string) (Resume, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.db.Resumes {
		if s.db.Resumes[i].CandidateID == candidateID && s.db.Resumes[i].SHA256 == sha256 {
			s.db.Resumes[i].Label = label
			s.db.Resumes[i].FilePath = filePath
			return s.db.Resumes[i], s.persistLocked()
		}
	}
	r := Resume{
		ID:          s.nextID(),
		CandidateID: candidateID,
		Label:       label,
		FilePath:    filePath,
		SHA256:      sha256,
		CreatedAt:   time.Now().UTC(),
	}
	s.db.Resumes = append(s.db.Resumes, r)
	return r, s.persistLocked()
}

func (s *LocalStore) ListResumes(_ context.Context, candidateID int64) ([]Resume, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []Resume
	for _, r := range s.db.Resumes {
		if r.CandidateID == candidateID {
			out = append(out, r)
		}
	}
	return out, nil
}

func (s *LocalStore) UpsertCompany(_ context.Context, c Company) (Company, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c.Policy == "" {
		c.Policy = "assisted"
	}
	for i := range s.db.Companies {
		if s.db.Companies[i].NormName == c.NormName {
			if c.Name != "" {
				s.db.Companies[i].Name = c.Name
			}
			if c.ATSType != "" {
				s.db.Companies[i].ATSType = c.ATSType
			}
			if c.BoardToken != "" {
				s.db.Companies[i].BoardToken = c.BoardToken
			}
			if c.Policy != "" {
				s.db.Companies[i].Policy = c.Policy
			}
			return s.db.Companies[i], s.persistLocked()
		}
	}
	c.ID = s.nextID()
	s.db.Companies = append(s.db.Companies, c)
	return c, s.persistLocked()
}

func (s *LocalStore) ListCompanies(_ context.Context) ([]Company, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Company, len(s.db.Companies))
	copy(out, s.db.Companies)
	return out, nil
}

func (s *LocalStore) GetOrCreateJobGroup(_ context.Context, companyID int64, normTitle, location string) (JobGroup, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	normLoc := strings.ToLower(strings.TrimSpace(location))
	for _, g := range s.db.JobGroups {
		if g.CompanyID == companyID && g.NormTitle == normTitle && strings.ToLower(strings.TrimSpace(g.Location)) == normLoc {
			return g, nil
		}
	}
	g := JobGroup{
		ID:        s.nextID(),
		CompanyID: companyID,
		NormTitle: normTitle,
		Location:  location,
	}
	s.db.JobGroups = append(s.db.JobGroups, g)
	return g, s.persistLocked()
}

func (s *LocalStore) ListJobGroupsByCompany(_ context.Context, companyID int64) ([]JobGroup, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []JobGroup
	for _, g := range s.db.JobGroups {
		if g.CompanyID == companyID {
			out = append(out, g)
		}
	}
	return out, nil
}

func (s *LocalStore) UpsertJobPosting(_ context.Context, p JobPosting) (JobPosting, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.db.JobPostings {
		if s.db.JobPostings[i].Source == p.Source && s.db.JobPostings[i].ExternalID == p.ExternalID {
			p.ID = s.db.JobPostings[i].ID
			p.DiscoveredAt = s.db.JobPostings[i].DiscoveredAt
			s.db.JobPostings[i] = p
			return p, s.persistLocked()
		}
	}
	p.ID = s.nextID()
	if p.DiscoveredAt.IsZero() {
		p.DiscoveredAt = time.Now().UTC()
	}
	s.db.JobPostings = append(s.db.JobPostings, p)
	return p, s.persistLocked()
}

func (s *LocalStore) GetJobPosting(_ context.Context, id int64) (JobPosting, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, p := range s.db.JobPostings {
		if p.ID == id {
			return s.enrichPostingLocked(p), nil
		}
	}
	return JobPosting{}, ErrNotFound
}

func (s *LocalStore) enrichPostingLocked(p JobPosting) JobPosting {
	for _, g := range s.db.JobGroups {
		if g.ID == p.JobGroupID {
			for _, c := range s.db.Companies {
				if c.ID == g.CompanyID {
					p.CompanyName = c.Name
					p.CompanyPolicy = c.Policy
					return p
				}
			}
		}
	}
	return p
}

func (s *LocalStore) ListJobPostings(_ context.Context) ([]JobPosting, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]JobPosting, 0, len(s.db.JobPostings))
	for _, p := range s.db.JobPostings {
		out = append(out, s.enrichPostingLocked(p))
	}
	return out, nil
}

func (s *LocalStore) MarkMissingPostingsClosed(_ context.Context, source string, activeExternalIDs map[string]bool) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	closed := 0
	for i := range s.db.JobPostings {
		if s.db.JobPostings[i].Source == source && s.db.JobPostings[i].ClosedAt == nil {
			if !activeExternalIDs[s.db.JobPostings[i].ExternalID] {
				s.db.JobPostings[i].ClosedAt = &now
				closed++
			}
		}
	}
	if closed > 0 {
		return closed, s.persistLocked()
	}
	return 0, nil
}

func (s *LocalStore) UpsertMatchResult(_ context.Context, m MatchResult) (MatchResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.db.MatchResults {
		ex := s.db.MatchResults[i]
		if ex.CandidateID == m.CandidateID && ex.JobPostingID == m.JobPostingID && ex.ScorerVersion == m.ScorerVersion {
			m.ID = ex.ID
			m.CreatedAt = time.Now().UTC()
			s.db.MatchResults[i] = m
			return m, s.persistLocked()
		}
	}
	m.ID = s.nextID()
	m.CreatedAt = time.Now().UTC()
	s.db.MatchResults = append(s.db.MatchResults, m)
	return m, s.persistLocked()
}

func (s *LocalStore) ListScoredJobs(_ context.Context, candidateID int64, f JobFilter) ([]ScoredJobView, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	latestMatch := make(map[int64]MatchResult)
	for _, m := range s.db.MatchResults {
		if m.CandidateID == candidateID {
			latestMatch[m.JobPostingID] = m
		}
	}
	appByGroup := make(map[int64]Application)
	for _, a := range s.db.Applications {
		if a.CandidateID == candidateID {
			appByGroup[a.JobGroupID] = a
		}
	}

	var out []ScoredJobView
	for _, rawP := range s.db.JobPostings {
		p := s.enrichPostingLocked(rawP)
		if f.Source != "" && !strings.EqualFold(p.Source, f.Source) {
			continue
		}
		var mPtr *MatchResult
		score := 0
		if m, ok := latestMatch[p.ID]; ok {
			mc := m
			mPtr = &mc
			score = m.Score
		}
		if score < f.MinScore {
			continue
		}
		view := ScoredJobView{
			Posting: p,
			Match:   mPtr,
		}
		if app, ok := appByGroup[p.JobGroupID]; ok {
			id := app.ID
			view.ApplicationID = &id
			view.ApplicationStatus = app.Status
		}
		if f.Status != "" {
			st := view.ApplicationStatus
			if st == "" {
				st = "untracked"
			}
			if !strings.EqualFold(st, f.Status) {
				continue
			}
		}
		out = append(out, view)
	}
	sort.Slice(out, func(i, j int) bool {
		si, sj := 0, 0
		if out[i].Match != nil {
			si = out[i].Match.Score
		}
		if out[j].Match != nil {
			sj = out[j].Match.Score
		}
		if si != sj {
			return si > sj
		}
		return out[i].Posting.DiscoveredAt.After(out[j].Posting.DiscoveredAt)
	})
	return out, nil
}

func (s *LocalStore) CreateApplication(_ context.Context, app Application) (Application, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Hard enforcement of UNIQUE (candidate_id, job_group_id) — Section 7.2 & Section 11
	for _, ex := range s.db.Applications {
		if ex.CandidateID == app.CandidateID && ex.JobGroupID == app.JobGroupID {
			return Application{}, ErrDuplicateApply
		}
	}
	app.ID = s.nextID()
	if app.CreatedAt.IsZero() {
		app.CreatedAt = time.Now().UTC()
	}
	if app.WorkflowID == "" {
		app.WorkflowID = fmt.Sprintf("wf-app-%d-grp-%d", app.ID, app.JobGroupID)
	}
	s.db.Applications = append(s.db.Applications, app)
	if err := s.persistLocked(); err != nil {
		return Application{}, err
	}
	return s.enrichAppLocked(app), nil
}

func (s *LocalStore) enrichAppLocked(app Application) Application {
	for _, p := range s.db.JobPostings {
		if p.ID == app.JobPostingID {
			ep := s.enrichPostingLocked(p)
			app.CompanyName = ep.CompanyName
			app.JobTitle = ep.Title
			app.PostingURL = ep.PostingURL
			app.ApplyURL = ep.ApplyURL
			app.Location = ep.Location
			break
		}
	}
	for _, m := range s.db.MatchResults {
		if m.CandidateID == app.CandidateID && m.JobPostingID == app.JobPostingID {
			app.MatchScore = m.Score
		}
	}
	return app
}

func (s *LocalStore) GetApplication(_ context.Context, id int64) (Application, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, a := range s.db.Applications {
		if a.ID == id {
			return s.enrichAppLocked(a), nil
		}
	}
	return Application{}, ErrNotFound
}

func (s *LocalStore) GetApplicationByGroup(_ context.Context, candidateID, jobGroupID int64) (*Application, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, a := range s.db.Applications {
		if a.CandidateID == candidateID && a.JobGroupID == jobGroupID {
			enriched := s.enrichAppLocked(a)
			return &enriched, nil
		}
	}
	return nil, nil
}

func (s *LocalStore) UpdateApplication(_ context.Context, app Application) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.db.Applications {
		if s.db.Applications[i].ID == app.ID {
			// Preserve immutable SubmitIntentAt once written (crash safety Section 14)
			if s.db.Applications[i].SubmitIntentAt != nil && app.SubmitIntentAt == nil {
				app.SubmitIntentAt = s.db.Applications[i].SubmitIntentAt
			}
			s.db.Applications[i] = app
			return s.persistLocked()
		}
	}
	return ErrNotFound
}

func (s *LocalStore) ListApplications(_ context.Context, f ApplicationFilter) ([]Application, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []Application
	for _, rawA := range s.db.Applications {
		a := s.enrichAppLocked(rawA)
		if f.From != nil && a.CreatedAt.Before(*f.From) {
			continue
		}
		if f.To != nil && a.CreatedAt.After(*f.To) {
			continue
		}
		if f.Company != "" && !strings.Contains(strings.ToLower(a.CompanyName), strings.ToLower(f.Company)) {
			continue
		}
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

func (s *LocalStore) GetApplicationDetail(_ context.Context, id int64) (ApplicationDetail, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var found *Application
	for _, a := range s.db.Applications {
		if a.ID == id {
			ea := s.enrichAppLocked(a)
			found = &ea
			break
		}
	}
	if found == nil {
		return ApplicationDetail{}, ErrNotFound
	}
	var posting JobPosting
	for _, p := range s.db.JobPostings {
		if p.ID == found.JobPostingID {
			posting = s.enrichPostingLocked(p)
			break
		}
	}
	var match *MatchResult
	for _, m := range s.db.MatchResults {
		if m.CandidateID == found.CandidateID && m.JobPostingID == found.JobPostingID {
			mc := m
			match = &mc
		}
	}
	var answers []ApplicationAnswer
	for _, ans := range s.db.ApplicationAnswers {
		if ans.ApplicationID == id {
			answers = append(answers, ans)
		}
	}
	var events []ApplicationEvent
	for _, ev := range s.db.ApplicationEvents {
		if ev.ApplicationID == id {
			events = append(events, ev)
		}
	}
	var evs []Evidence
	for _, ev := range s.db.Evidence {
		if ev.ApplicationID == id {
			evs = append(evs, ev)
		}
	}
	var tasks []ManualTask
	for _, t := range s.db.ManualTasks {
		if t.ApplicationID == id {
			tasks = append(tasks, s.enrichTaskLocked(t))
		}
	}
	return ApplicationDetail{
		Application: *found,
		Posting:     posting,
		Match:       match,
		Answers:     answers,
		Events:      events,
		Evidence:    evs,
		ManualTasks: tasks,
	}, nil
}

func (s *LocalStore) SaveApplicationAnswer(_ context.Context, a ApplicationAnswer) (ApplicationAnswer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.db.ApplicationAnswers {
		if s.db.ApplicationAnswers[i].ApplicationID == a.ApplicationID &&
			strings.EqualFold(s.db.ApplicationAnswers[i].FieldLabel, a.FieldLabel) {
			a.ID = s.db.ApplicationAnswers[i].ID
			s.db.ApplicationAnswers[i] = a
			return a, s.persistLocked()
		}
	}
	a.ID = s.nextID()
	s.db.ApplicationAnswers = append(s.db.ApplicationAnswers, a)
	return a, s.persistLocked()
}

func (s *LocalStore) ListApplicationAnswers(_ context.Context, appID int64) ([]ApplicationAnswer, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []ApplicationAnswer
	for _, a := range s.db.ApplicationAnswers {
		if a.ApplicationID == appID {
			out = append(out, a)
		}
	}
	return out, nil
}

func (s *LocalStore) UpsertApprovedAnswer(_ context.Context, a ApprovedAnswer) (ApprovedAnswer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if a.Scope == "" {
		a.Scope = "global"
	}
	for i := range s.db.ApprovedAnswers {
		ex := s.db.ApprovedAnswers[i]
		if ex.CandidateID == a.CandidateID && ex.QuestionNorm == a.QuestionNorm && ex.Scope == a.Scope {
			a.ID = ex.ID
			a.ApprovedAt = time.Now().UTC()
			s.db.ApprovedAnswers[i] = a
			return a, s.persistLocked()
		}
	}
	a.ID = s.nextID()
	a.ApprovedAt = time.Now().UTC()
	s.db.ApprovedAnswers = append(s.db.ApprovedAnswers, a)
	return a, s.persistLocked()
}

func (s *LocalStore) ListApprovedAnswers(_ context.Context, candidateID int64) ([]ApprovedAnswer, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []ApprovedAnswer
	for _, a := range s.db.ApprovedAnswers {
		if a.CandidateID == candidateID {
			out = append(out, a)
		}
	}
	return out, nil
}

func (s *LocalStore) AppendEvent(_ context.Context, appID int64, eventType string, detail any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var raw json.RawMessage
	if detail != nil {
		b, err := json.Marshal(detail)
		if err == nil {
			raw = b
		}
	}
	s.db.ApplicationEvents = append(s.db.ApplicationEvents, ApplicationEvent{
		ID:            s.nextID(),
		ApplicationID: appID,
		Type:          eventType,
		Detail:        raw,
		CreatedAt:     time.Now().UTC(),
	})
	return s.persistLocked()
}

func (s *LocalStore) AddEvidence(_ context.Context, e Evidence) (Evidence, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e.ID = s.nextID()
	if e.CreatedAt.IsZero() {
		e.CreatedAt = time.Now().UTC()
	}
	s.db.Evidence = append(s.db.Evidence, e)
	return e, s.persistLocked()
}

func (s *LocalStore) ListEvidence(_ context.Context, appID int64) ([]Evidence, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []Evidence
	for _, e := range s.db.Evidence {
		if e.ApplicationID == appID {
			out = append(out, e)
		}
	}
	return out, nil
}

func (s *LocalStore) enrichTaskLocked(t ManualTask) ManualTask {
	for _, a := range s.db.Applications {
		if a.ID == t.ApplicationID {
			ea := s.enrichAppLocked(a)
			t.CompanyName = ea.CompanyName
			t.JobTitle = ea.JobTitle
			t.PostingURL = ea.PostingURL
			t.ApplyURL = ea.ApplyURL
			break
		}
	}
	return t
}

func (s *LocalStore) CreateManualTask(_ context.Context, t ManualTask) (ManualTask, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t.ID = s.nextID()
	t.CreatedAt = time.Now().UTC()
	s.db.ManualTasks = append(s.db.ManualTasks, t)
	if err := s.persistLocked(); err != nil {
		return ManualTask{}, err
	}
	return s.enrichTaskLocked(t), nil
}

func (s *LocalStore) ListManualTasks(_ context.Context, onlyPending bool) ([]ManualTask, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []ManualTask
	for _, t := range s.db.ManualTasks {
		if onlyPending && t.ResolvedAt != nil {
			continue
		}
		out = append(out, s.enrichTaskLocked(t))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

func (s *LocalStore) ResolveManualTask(_ context.Context, taskID int64, resolution json.RawMessage) (ManualTask, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.db.ManualTasks {
		if s.db.ManualTasks[i].ID == taskID {
			now := time.Now().UTC()
			s.db.ManualTasks[i].Resolution = resolution
			s.db.ManualTasks[i].ResolvedAt = &now
			if err := s.persistLocked(); err != nil {
				return ManualTask{}, err
			}
			return s.enrichTaskLocked(s.db.ManualTasks[i]), nil
		}
	}
	return ManualTask{}, ErrNotFound
}

func (s *LocalStore) UpsertSiteAccount(_ context.Context, acc SiteAccount) (SiteAccount, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.db.SiteAccounts {
		if s.db.SiteAccounts[i].CandidateID == acc.CandidateID && s.db.SiteAccounts[i].Domain == acc.Domain {
			acc.ID = s.db.SiteAccounts[i].ID
			s.db.SiteAccounts[i] = acc
			return acc, s.persistLocked()
		}
	}
	acc.ID = s.nextID()
	s.db.SiteAccounts = append(s.db.SiteAccounts, acc)
	return acc, s.persistLocked()
}

func (s *LocalStore) GetSiteAccount(_ context.Context, candidateID int64, domain string) (*SiteAccount, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, acc := range s.db.SiteAccounts {
		if acc.CandidateID == candidateID && acc.Domain == domain {
			cp := acc
			return &cp, nil
		}
	}
	return nil, nil
}

func (s *LocalStore) RecordLLMUsage(_ context.Context, provider, model, purpose string, tokensIn, tokensOut int, costUSD float64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	s.db.LLMUsage = append(s.db.LLMUsage, llmUsageEntry{
		Date:      now.Format("2006-01-02"),
		Provider:  provider,
		Model:     model,
		Purpose:   purpose,
		TokensIn:  tokensIn,
		TokensOut: tokensOut,
		CostUSD:   costUSD,
		CreatedAt: now,
	})
	return s.persistLocked()
}

func (s *LocalStore) GetTodayLLMSpendUSD(_ context.Context) (float64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	today := time.Now().UTC().Format("2006-01-02")
	var total float64
	for _, u := range s.db.LLMUsage {
		if u.Date == today {
			total += u.CostUSD
		}
	}
	return total, nil
}

func (s *LocalStore) CountTodaySubmits(_ context.Context, candidateID int64) (int, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	today := time.Now().UTC().Format("2006-01-02")
	count := 0
	for _, a := range s.db.Applications {
		if a.CandidateID != candidateID {
			continue
		}
		if a.SubmitIntentAt != nil && a.SubmitIntentAt.UTC().Format("2006-01-02") == today {
			count++
		} else if a.AppliedAt != nil && a.AppliedAt.UTC().Format("2006-01-02") == today {
			count++
		}
	}
	return count, nil
}

func (s *LocalStore) CountCompanySubmits30d(_ context.Context, candidateID, companyID int64) (int, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	groupBelongs := make(map[int64]bool)
	for _, g := range s.db.JobGroups {
		if g.CompanyID == companyID {
			groupBelongs[g.ID] = true
		}
	}
	cutoff := time.Now().UTC().AddDate(0, 0, -30)
	count := 0
	for _, a := range s.db.Applications {
		if a.CandidateID == candidateID && groupBelongs[a.JobGroupID] {
			if (a.SubmitIntentAt != nil && a.SubmitIntentAt.After(cutoff)) ||
				(a.AppliedAt != nil && a.AppliedAt.After(cutoff)) {
				count++
			}
		}
	}
	return count, nil
}

func (s *LocalStore) RecordAdapterReview(_ context.Context, atsType string, appID int64, hadCorrections, failed bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.db.AdapterReviews = append(s.db.AdapterReviews, AdapterReview{
		ID:             s.nextID(),
		ATSType:        atsType,
		ApplicationID:  appID,
		HadCorrections: hadCorrections,
		Failed:         failed,
		ReviewedAt:     time.Now().UTC(),
	})
	return s.persistLocked()
}

func (s *LocalStore) GetAdapterCleanStreak(_ context.Context, atsType string) (int, int, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	clean := 0
	failures := 0
	countingClean := true
	countingFail := true
	for i := len(s.db.AdapterReviews) - 1; i >= 0; i-- {
		r := s.db.AdapterReviews[i]
		if !strings.EqualFold(r.ATSType, atsType) {
			continue
		}
		if countingClean {
			if !r.HadCorrections && !r.Failed {
				clean++
			} else {
				countingClean = false
			}
		}
		if countingFail {
			if r.Failed {
				failures++
			} else {
				countingFail = false
			}
		}
		if !countingClean && !countingFail {
			break
		}
	}
	return clean, failures, nil
}

func (s *LocalStore) GetOverviewStats(ctx context.Context, candidateID int64, paused bool) (OverviewStats, error) {
	spend, _ := s.GetTodayLLMSpendUSD(ctx)
	submitsToday, _ := s.CountTodaySubmits(ctx, candidateID)

	s.mu.RLock()
	defer s.mu.RUnlock()

	stats := OverviewStats{
		TotalJobsDiscovered: len(s.db.JobPostings),
		SubmitsToday:        submitsToday,
		LLMSpendTodayUSD:    spend,
		StatusCounts:        make(map[string]int),
		AdapterCleanStreaks: make(map[string]int),
		SystemPaused:        paused,
	}
	for _, a := range s.db.Applications {
		if a.CandidateID != candidateID {
			continue
		}
		stats.StatusCounts[a.Status]++
		switch a.Status {
		case StatusShortlisted, StatusReady:
			stats.ShortlistedCount++
		case StatusApplied, StatusInterview:
			stats.AppliedVerifiedCount++
		case StatusUnconfirmed:
			stats.UnconfirmedCount++
		case StatusAwaitingApproval:
			stats.AwaitingApproval++
		}
	}
	for _, t := range s.db.ManualTasks {
		if t.ResolvedAt == nil {
			stats.PendingManualTasks++
		}
	}
	for _, ats := range []string{"greenhouse", "lever", "ashby", "workday", "mock"} {
		clean := 0
		for i := len(s.db.AdapterReviews) - 1; i >= 0; i-- {
			r := s.db.AdapterReviews[i]
			if !strings.EqualFold(r.ATSType, ats) {
				continue
			}
			if !r.HadCorrections && !r.Failed {
				clean++
			} else {
				break
			}
		}
		stats.AdapterCleanStreaks[ats] = clean
	}
	return stats, nil
}

func (s *LocalStore) WipeAll(_ context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.db = localDB{NextID: 1}
	return s.persistLocked()
}

func (s *LocalStore) Close() error { return nil }
