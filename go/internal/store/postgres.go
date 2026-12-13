package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/lib/pq"
)

// PostgresStore implements Repository backed by PostgreSQL 16 + pgvector (migrations/001_init.sql).
type PostgresStore struct {
	db *sql.DB
}

func NewPostgresStore(dsn string) (*PostgresStore, error) {
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		return nil, fmt.Errorf("open postgres: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ping postgres: %w", err)
	}
	return &PostgresStore{db: db}, nil
}

func (p *PostgresStore) UpsertCandidate(ctx context.Context, fullName string, cfgJSON json.RawMessage) (Candidate, error) {
	var c Candidate
	err := p.db.QueryRowContext(ctx, `SELECT id, full_name, config, created_at FROM candidates ORDER BY id ASC LIMIT 1`).
		Scan(&c.ID, &c.FullName, &c.Config, &c.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		err = p.db.QueryRowContext(ctx,
			`INSERT INTO candidates (full_name, config) VALUES ($1, $2) RETURNING id, full_name, config, created_at`,
			fullName, cfgJSON).Scan(&c.ID, &c.FullName, &c.Config, &c.CreatedAt)
		return c, err
	}
	if err != nil {
		return Candidate{}, err
	}
	err = p.db.QueryRowContext(ctx,
		`UPDATE candidates SET full_name = $1, config = $2 WHERE id = $3 RETURNING id, full_name, config, created_at`,
		fullName, cfgJSON, c.ID).Scan(&c.ID, &c.FullName, &c.Config, &c.CreatedAt)
	return c, err
}

func (p *PostgresStore) GetPrimaryCandidate(ctx context.Context) (Candidate, error) {
	var c Candidate
	err := p.db.QueryRowContext(ctx, `SELECT id, full_name, config, created_at FROM candidates ORDER BY id ASC LIMIT 1`).
		Scan(&c.ID, &c.FullName, &c.Config, &c.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Candidate{}, ErrNotFound
	}
	return c, err
}

func (p *PostgresStore) UpsertFact(ctx context.Context, candidateID int64, key string, value json.RawMessage, source string, verified bool) (CandidateFact, error) {
	var f CandidateFact
	err := p.db.QueryRowContext(ctx, `
		INSERT INTO candidate_facts (candidate_id, key, value, source, verified, updated_at)
		VALUES ($1, $2, $3, $4, $5, now())
		ON CONFLICT (candidate_id, key) DO UPDATE
		SET value = CASE WHEN candidate_facts.source = 'user' AND candidate_facts.verified AND EXCLUDED.source = 'resume'
		                 THEN candidate_facts.value ELSE EXCLUDED.value END,
		    source = CASE WHEN candidate_facts.source = 'user' AND candidate_facts.verified AND EXCLUDED.source = 'resume'
		                  THEN candidate_facts.source ELSE EXCLUDED.source END,
		    verified = CASE WHEN candidate_facts.source = 'user' AND candidate_facts.verified AND EXCLUDED.source = 'resume'
		                    THEN candidate_facts.verified ELSE EXCLUDED.verified END,
		    updated_at = now()
		RETURNING id, candidate_id, key, value, source, verified, updated_at`,
		candidateID, key, value, source, verified).
		Scan(&f.ID, &f.CandidateID, &f.Key, &f.Value, &f.Source, &f.Verified, &f.UpdatedAt)
	return f, err
}

func (p *PostgresStore) ListFacts(ctx context.Context, candidateID int64) ([]CandidateFact, error) {
	rows, err := p.db.QueryContext(ctx,
		`SELECT id, candidate_id, key, value, source, verified, updated_at FROM candidate_facts WHERE candidate_id = $1 ORDER BY key`,
		candidateID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CandidateFact
	for rows.Next() {
		var f CandidateFact
		if err := rows.Scan(&f.ID, &f.CandidateID, &f.Key, &f.Value, &f.Source, &f.Verified, &f.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (p *PostgresStore) UpsertResume(ctx context.Context, candidateID int64, label, filePath, sha256 string) (Resume, error) {
	var r Resume
	err := p.db.QueryRowContext(ctx, `
		INSERT INTO resumes (candidate_id, label, file_path, sha256)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (candidate_id, sha256) DO UPDATE SET label = EXCLUDED.label, file_path = EXCLUDED.file_path
		RETURNING id, candidate_id, label, file_path, sha256, created_at`,
		candidateID, label, filePath, sha256).
		Scan(&r.ID, &r.CandidateID, &r.Label, &r.FilePath, &r.SHA256, &r.CreatedAt)
	return r, err
}

func (p *PostgresStore) ListResumes(ctx context.Context, candidateID int64) ([]Resume, error) {
	rows, err := p.db.QueryContext(ctx,
		`SELECT id, candidate_id, label, file_path, sha256, created_at FROM resumes WHERE candidate_id = $1 ORDER BY created_at DESC`,
		candidateID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Resume
	for rows.Next() {
		var r Resume
		if err := rows.Scan(&r.ID, &r.CandidateID, &r.Label, &r.FilePath, &r.SHA256, &r.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (p *PostgresStore) UpsertCompany(ctx context.Context, c Company) (Company, error) {
	if c.Policy == "" {
		c.Policy = "assisted"
	}
	var out Company
	err := p.db.QueryRowContext(ctx, `
		INSERT INTO companies (name, norm_name, ats_type, board_token, policy)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (norm_name) DO UPDATE
		SET name = EXCLUDED.name,
		    ats_type = COALESCE(NULLIF(EXCLUDED.ats_type,''), companies.ats_type),
		    board_token = COALESCE(NULLIF(EXCLUDED.board_token,''), companies.board_token),
		    policy = EXCLUDED.policy
		RETURNING id, name, norm_name, COALESCE(ats_type,''), COALESCE(board_token,''), policy`,
		c.Name, c.NormName, c.ATSType, c.BoardToken, c.Policy).
		Scan(&out.ID, &out.Name, &out.NormName, &out.ATSType, &out.BoardToken, &out.Policy)
	return out, err
}

func (p *PostgresStore) ListCompanies(ctx context.Context) ([]Company, error) {
	rows, err := p.db.QueryContext(ctx, `SELECT id, name, norm_name, COALESCE(ats_type,''), COALESCE(board_token,''), policy FROM companies ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Company
	for rows.Next() {
		var c Company
		if err := rows.Scan(&c.ID, &c.Name, &c.NormName, &c.ATSType, &c.BoardToken, &c.Policy); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (p *PostgresStore) GetOrCreateJobGroup(ctx context.Context, companyID int64, normTitle, location string) (JobGroup, error) {
	var g JobGroup
	err := p.db.QueryRowContext(ctx,
		`SELECT id, company_id, norm_title, COALESCE(location,'') FROM job_groups WHERE company_id = $1 AND norm_title = $2 AND LOWER(COALESCE(location,'')) = LOWER($3) LIMIT 1`,
		companyID, normTitle, location).Scan(&g.ID, &g.CompanyID, &g.NormTitle, &g.Location)
	if err == nil {
		return g, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return JobGroup{}, err
	}
	err = p.db.QueryRowContext(ctx,
		`INSERT INTO job_groups (company_id, norm_title, location) VALUES ($1, $2, $3) RETURNING id, company_id, norm_title, COALESCE(location,'')`,
		companyID, normTitle, location).Scan(&g.ID, &g.CompanyID, &g.NormTitle, &g.Location)
	return g, err
}

func (p *PostgresStore) ListJobGroupsByCompany(ctx context.Context, companyID int64) ([]JobGroup, error) {
	rows, err := p.db.QueryContext(ctx,
		`SELECT id, company_id, norm_title, COALESCE(location,'') FROM job_groups WHERE company_id = $1`, companyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []JobGroup
	for rows.Next() {
		var g JobGroup
		if err := rows.Scan(&g.ID, &g.CompanyID, &g.NormTitle, &g.Location); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func (p *PostgresStore) UpsertJobPosting(ctx context.Context, jp JobPosting) (JobPosting, error) {
	var salary any
	if len(jp.Salary) > 0 {
		salary = jp.Salary
	}
	err := p.db.QueryRowContext(ctx, `
		INSERT INTO job_postings (job_group_id, source, external_id, title, description, desc_hash, posting_url, apply_url, location, work_mode, exp_min, exp_max, salary)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)
		ON CONFLICT (source, external_id) DO UPDATE
		SET title = EXCLUDED.title, description = EXCLUDED.description, desc_hash = EXCLUDED.desc_hash,
		    posting_url = EXCLUDED.posting_url, apply_url = EXCLUDED.apply_url, location = EXCLUDED.location,
		    work_mode = EXCLUDED.work_mode, exp_min = EXCLUDED.exp_min, exp_max = EXCLUDED.exp_max, closed_at = NULL
		RETURNING id, discovered_at`,
		jp.JobGroupID, jp.Source, jp.ExternalID, jp.Title, jp.Description, jp.DescHash,
		jp.PostingURL, jp.ApplyURL, jp.Location, jp.WorkMode, jp.ExpMin, jp.ExpMax, salary).
		Scan(&jp.ID, &jp.DiscoveredAt)
	return jp, err
}

func (p *PostgresStore) GetJobPosting(ctx context.Context, id int64) (JobPosting, error) {
	var jp JobPosting
	err := p.db.QueryRowContext(ctx, `
		SELECT jp.id, jp.job_group_id, c.name, c.policy, jp.source, jp.external_id, jp.title,
		       COALESCE(jp.description,''), COALESCE(jp.desc_hash,''), jp.posting_url, COALESCE(jp.apply_url,''),
		       COALESCE(jp.location,''), COALESCE(jp.work_mode,''), jp.exp_min, jp.exp_max, jp.discovered_at, jp.closed_at
		FROM job_postings jp
		JOIN job_groups jg ON jg.id = jp.job_group_id
		JOIN companies c ON c.id = jg.company_id
		WHERE jp.id = $1`, id).
		Scan(&jp.ID, &jp.JobGroupID, &jp.CompanyName, &jp.CompanyPolicy, &jp.Source, &jp.ExternalID, &jp.Title,
			&jp.Description, &jp.DescHash, &jp.PostingURL, &jp.ApplyURL, &jp.Location, &jp.WorkMode,
			&jp.ExpMin, &jp.ExpMax, &jp.DiscoveredAt, &jp.ClosedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return JobPosting{}, ErrNotFound
	}
	return jp, err
}

func (p *PostgresStore) ListJobPostings(ctx context.Context) ([]JobPosting, error) {
	rows, err := p.db.QueryContext(ctx, `
		SELECT jp.id, jp.job_group_id, c.name, c.policy, jp.source, jp.external_id, jp.title,
		       COALESCE(jp.description,''), COALESCE(jp.desc_hash,''), jp.posting_url, COALESCE(jp.apply_url,''),
		       COALESCE(jp.location,''), COALESCE(jp.work_mode,''), jp.exp_min, jp.exp_max, jp.discovered_at, jp.closed_at
		FROM job_postings jp
		JOIN job_groups jg ON jg.id = jp.job_group_id
		JOIN companies c ON c.id = jg.company_id
		ORDER BY jp.discovered_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []JobPosting
	for rows.Next() {
		var jp JobPosting
		if err := rows.Scan(&jp.ID, &jp.JobGroupID, &jp.CompanyName, &jp.CompanyPolicy, &jp.Source, &jp.ExternalID, &jp.Title,
			&jp.Description, &jp.DescHash, &jp.PostingURL, &jp.ApplyURL, &jp.Location, &jp.WorkMode,
			&jp.ExpMin, &jp.ExpMax, &jp.DiscoveredAt, &jp.ClosedAt); err != nil {
			return nil, err
		}
		out = append(out, jp)
	}
	return out, rows.Err()
}

func (p *PostgresStore) MarkMissingPostingsClosed(ctx context.Context, source string, activeExternalIDs map[string]bool) (int, error) {
	postings, err := p.ListJobPostings(ctx)
	if err != nil {
		return 0, err
	}
	closed := 0
	for _, jp := range postings {
		if jp.Source == source && jp.ClosedAt == nil && !activeExternalIDs[jp.ExternalID] {
			if _, err := p.db.ExecContext(ctx, `UPDATE job_postings SET closed_at = now() WHERE id = $1`, jp.ID); err == nil {
				closed++
			}
		}
	}
	return closed, nil
}

func (p *PostgresStore) UpsertMatchResult(ctx context.Context, m MatchResult) (MatchResult, error) {
	err := p.db.QueryRowContext(ctx, `
		INSERT INTO match_results (candidate_id, job_posting_id, score, breakdown, explanation, scorer_version)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (candidate_id, job_posting_id, scorer_version) DO UPDATE
		SET score = EXCLUDED.score, breakdown = EXCLUDED.breakdown, explanation = EXCLUDED.explanation, created_at = now()
		RETURNING id, created_at`,
		m.CandidateID, m.JobPostingID, m.Score, m.Breakdown, m.Explanation, m.ScorerVersion).
		Scan(&m.ID, &m.CreatedAt)
	return m, err
}

func (p *PostgresStore) ListScoredJobs(ctx context.Context, candidateID int64, f JobFilter) ([]ScoredJobView, error) {
	postings, err := p.ListJobPostings(ctx)
	if err != nil {
		return nil, err
	}
	var out []ScoredJobView
	for _, jp := range postings {
		if f.Source != "" && !strings.EqualFold(jp.Source, f.Source) {
			continue
		}
		var m MatchResult
		var mPtr *MatchResult
		score := 0
		err := p.db.QueryRowContext(ctx, `
			SELECT id, candidate_id, job_posting_id, score, breakdown, explanation, scorer_version, created_at
			FROM match_results WHERE candidate_id = $1 AND job_posting_id = $2 ORDER BY created_at DESC LIMIT 1`,
			candidateID, jp.ID).Scan(&m.ID, &m.CandidateID, &m.JobPostingID, &m.Score, &m.Breakdown, &m.Explanation, &m.ScorerVersion, &m.CreatedAt)
		if err == nil {
			mPtr = &m
			score = m.Score
		}
		if score < f.MinScore {
			continue
		}
		view := ScoredJobView{Posting: jp, Match: mPtr}
		app, _ := p.GetApplicationByGroup(ctx, candidateID, jp.JobGroupID)
		if app != nil {
			view.ApplicationID = &app.ID
			view.ApplicationStatus = app.Status
		}
		if f.Status != "" && !strings.EqualFold(view.ApplicationStatus, f.Status) {
			continue
		}
		out = append(out, view)
	}
	return out, nil
}

func (p *PostgresStore) CreateApplication(ctx context.Context, app Application) (Application, error) {
	if app.WorkflowID == "" {
		app.WorkflowID = fmt.Sprintf("wf-grp-%d-%d", app.CandidateID, app.JobGroupID)
	}
	var ck any
	if len(app.Checkpoint) > 0 {
		ck = app.Checkpoint
	}
	err := p.db.QueryRowContext(ctx, `
		INSERT INTO applications (candidate_id, job_group_id, job_posting_id, resume_id, status, ats_type, workflow_id, checkpoint)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
		RETURNING id, created_at`,
		app.CandidateID, app.JobGroupID, app.JobPostingID, app.ResumeID, app.Status, app.ATSType, app.WorkflowID, ck).
		Scan(&app.ID, &app.CreatedAt)
	if err != nil {
		if strings.Contains(err.Error(), "duplicate key") {
			return Application{}, ErrDuplicateApply
		}
		return Application{}, err
	}
	return p.GetApplication(ctx, app.ID)
}

func (p *PostgresStore) GetApplication(ctx context.Context, id int64) (Application, error) {
	var a Application
	err := p.db.QueryRowContext(ctx, `
		SELECT a.id, a.candidate_id, a.job_group_id, a.job_posting_id, a.resume_id, a.status,
		       COALESCE(a.ats_type,''), COALESCE(a.workflow_id,''), COALESCE(a.checkpoint, '{}'::jsonb),
		       a.submit_intent_at, a.applied_at, a.created_at,
		       c.name, jp.title, jp.posting_url, COALESCE(jp.apply_url,''), COALESCE(jp.location,''),
		       COALESCE((SELECT score FROM match_results mr WHERE mr.candidate_id = a.candidate_id AND mr.job_posting_id = a.job_posting_id ORDER BY mr.created_at DESC LIMIT 1), 0)
		FROM applications a
		JOIN job_postings jp ON jp.id = a.job_posting_id
		JOIN job_groups jg ON jg.id = a.job_group_id
		JOIN companies c ON c.id = jg.company_id
		WHERE a.id = $1`, id).
		Scan(&a.ID, &a.CandidateID, &a.JobGroupID, &a.JobPostingID, &a.ResumeID, &a.Status,
			&a.ATSType, &a.WorkflowID, &a.Checkpoint, &a.SubmitIntentAt, &a.AppliedAt, &a.CreatedAt,
			&a.CompanyName, &a.JobTitle, &a.PostingURL, &a.ApplyURL, &a.Location, &a.MatchScore)
	if errors.Is(err, sql.ErrNoRows) {
		return Application{}, ErrNotFound
	}
	return a, err
}

func (p *PostgresStore) GetApplicationByGroup(ctx context.Context, candidateID, jobGroupID int64) (*Application, error) {
	var id int64
	err := p.db.QueryRowContext(ctx, `SELECT id FROM applications WHERE candidate_id = $1 AND job_group_id = $2`, candidateID, jobGroupID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	a, err := p.GetApplication(ctx, id)
	if err != nil {
		return nil, err
	}
	return &a, nil
}

func (p *PostgresStore) UpdateApplication(ctx context.Context, app Application) error {
	var ck any
	if len(app.Checkpoint) > 0 {
		ck = app.Checkpoint
	}
	_, err := p.db.ExecContext(ctx, `
		UPDATE applications
		SET status = $1, checkpoint = $2,
		    submit_intent_at = COALESCE(applications.submit_intent_at, $3),
		    applied_at = $4
		WHERE id = $5`,
		app.Status, ck, app.SubmitIntentAt, app.AppliedAt, app.ID)
	return err
}

func (p *PostgresStore) ListApplications(ctx context.Context, f ApplicationFilter) ([]Application, error) {
	rows, err := p.db.QueryContext(ctx, `SELECT id FROM applications ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err == nil {
			ids = append(ids, id)
		}
	}
	var out []Application
	for _, id := range ids {
		a, err := p.GetApplication(ctx, id)
		if err != nil {
			continue
		}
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
	return out, nil
}

func (p *PostgresStore) GetApplicationDetail(ctx context.Context, id int64) (ApplicationDetail, error) {
	app, err := p.GetApplication(ctx, id)
	if err != nil {
		return ApplicationDetail{}, err
	}
	jp, _ := p.GetJobPosting(ctx, app.JobPostingID)
	answers, _ := p.ListApplicationAnswers(ctx, id)
	evs, _ := p.ListEvidence(ctx, id)

	evRows, _ := p.db.QueryContext(ctx, `SELECT id, application_id, type, COALESCE(detail, '{}'::jsonb), created_at FROM application_events WHERE application_id = $1 ORDER BY created_at ASC`, id)
	var events []ApplicationEvent
	if evRows != nil {
		defer evRows.Close()
		for evRows.Next() {
			var e ApplicationEvent
			if err := evRows.Scan(&e.ID, &e.ApplicationID, &e.Type, &e.Detail, &e.CreatedAt); err == nil {
				events = append(events, e)
			}
		}
	}
	allTasks, _ := p.ListManualTasks(ctx, false)
	var tasks []ManualTask
	for _, t := range allTasks {
		if t.ApplicationID == id {
			tasks = append(tasks, t)
		}
	}
	return ApplicationDetail{
		Application: app,
		Posting:     jp,
		Answers:     answers,
		Events:      events,
		Evidence:    evs,
		ManualTasks: tasks,
	}, nil
}

func (p *PostgresStore) SaveApplicationAnswer(ctx context.Context, a ApplicationAnswer) (ApplicationAnswer, error) {
	err := p.db.QueryRowContext(ctx, `
		INSERT INTO application_answers (application_id, field_label, value, origin, fact_ids, read_back_ok)
		VALUES ($1, $2, $3, $4, $5, $6) RETURNING id`,
		a.ApplicationID, a.FieldLabel, a.Value, a.Origin, pq.Array(a.FactIDs), a.ReadBackOK).Scan(&a.ID)
	return a, err
}

func (p *PostgresStore) ListApplicationAnswers(ctx context.Context, appID int64) ([]ApplicationAnswer, error) {
	rows, err := p.db.QueryContext(ctx,
		`SELECT id, application_id, field_label, COALESCE(value,''), origin, fact_ids, read_back_ok FROM application_answers WHERE application_id = $1`, appID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ApplicationAnswer
	for rows.Next() {
		var a ApplicationAnswer
		if err := rows.Scan(&a.ID, &a.ApplicationID, &a.FieldLabel, &a.Value, &a.Origin, pq.Array(&a.FactIDs), &a.ReadBackOK); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (p *PostgresStore) UpsertApprovedAnswer(ctx context.Context, a ApprovedAnswer) (ApprovedAnswer, error) {
	if a.Scope == "" {
		a.Scope = "global"
	}
	err := p.db.QueryRowContext(ctx, `
		INSERT INTO approved_answers (candidate_id, question_norm, answer, scope, fact_ids)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (candidate_id, question_norm, scope) DO UPDATE
		SET answer = EXCLUDED.answer, fact_ids = EXCLUDED.fact_ids, approved_at = now()
		RETURNING id, approved_at`,
		a.CandidateID, a.QuestionNorm, a.Answer, a.Scope, pq.Array(a.FactIDs)).Scan(&a.ID, &a.ApprovedAt)
	return a, err
}

func (p *PostgresStore) ListApprovedAnswers(ctx context.Context, candidateID int64) ([]ApprovedAnswer, error) {
	rows, err := p.db.QueryContext(ctx,
		`SELECT id, candidate_id, question_norm, answer, scope, fact_ids, approved_at FROM approved_answers WHERE candidate_id = $1 ORDER BY approved_at DESC`, candidateID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ApprovedAnswer
	for rows.Next() {
		var a ApprovedAnswer
		if err := rows.Scan(&a.ID, &a.CandidateID, &a.QuestionNorm, &a.Answer, &a.Scope, pq.Array(&a.FactIDs), &a.ApprovedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (p *PostgresStore) AppendEvent(ctx context.Context, appID int64, eventType string, detail any) error {
	var raw any
	if detail != nil {
		if b, err := json.Marshal(detail); err == nil {
			raw = b
		}
	}
	_, err := p.db.ExecContext(ctx, `INSERT INTO application_events (application_id, type, detail) VALUES ($1, $2, $3)`, appID, eventType, raw)
	return err
}

func (p *PostgresStore) AddEvidence(ctx context.Context, e Evidence) (Evidence, error) {
	err := p.db.QueryRowContext(ctx,
		`INSERT INTO evidence (application_id, kind, strength, artifact_path) VALUES ($1, $2, $3, $4) RETURNING id, created_at`,
		e.ApplicationID, e.Kind, e.Strength, e.ArtifactPath).Scan(&e.ID, &e.CreatedAt)
	return e, err
}

func (p *PostgresStore) ListEvidence(ctx context.Context, appID int64) ([]Evidence, error) {
	rows, err := p.db.QueryContext(ctx,
		`SELECT id, application_id, kind, strength, COALESCE(artifact_path,''), created_at FROM evidence WHERE application_id = $1`, appID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Evidence
	for rows.Next() {
		var e Evidence
		if err := rows.Scan(&e.ID, &e.ApplicationID, &e.Kind, &e.Strength, &e.ArtifactPath, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (p *PostgresStore) CreateManualTask(ctx context.Context, t ManualTask) (ManualTask, error) {
	err := p.db.QueryRowContext(ctx,
		`INSERT INTO manual_tasks (application_id, reason, prompt) VALUES ($1, $2, $3) RETURNING id, created_at`,
		t.ApplicationID, t.Reason, t.Prompt).Scan(&t.ID, &t.CreatedAt)
	return t, err
}

func (p *PostgresStore) ListManualTasks(ctx context.Context, onlyPending bool) ([]ManualTask, error) {
	q := `SELECT mt.id, mt.application_id, c.name, jp.title, jp.posting_url, COALESCE(jp.apply_url,''),
	             mt.reason, mt.prompt, COALESCE(mt.resolution, '{}'::jsonb), mt.created_at, mt.resolved_at
	      FROM manual_tasks mt
	      JOIN applications a ON a.id = mt.application_id
	      JOIN job_postings jp ON jp.id = a.job_posting_id
	      JOIN job_groups jg ON jg.id = a.job_group_id
	      JOIN companies c ON c.id = jg.company_id`
	if onlyPending {
		q += ` WHERE mt.resolved_at IS NULL`
	}
	q += ` ORDER BY mt.created_at DESC`
	rows, err := p.db.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ManualTask
	for rows.Next() {
		var t ManualTask
		if err := rows.Scan(&t.ID, &t.ApplicationID, &t.CompanyName, &t.JobTitle, &t.PostingURL, &t.ApplyURL,
			&t.Reason, &t.Prompt, &t.Resolution, &t.CreatedAt, &t.ResolvedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (p *PostgresStore) ResolveManualTask(ctx context.Context, taskID int64, resolution json.RawMessage) (ManualTask, error) {
	var t ManualTask
	err := p.db.QueryRowContext(ctx,
		`UPDATE manual_tasks SET resolution = $1, resolved_at = now() WHERE id = $2
		 RETURNING id, application_id, reason, prompt, COALESCE(resolution, '{}'::jsonb), created_at, resolved_at`,
		resolution, taskID).Scan(&t.ID, &t.ApplicationID, &t.Reason, &t.Prompt, &t.Resolution, &t.CreatedAt, &t.ResolvedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return ManualTask{}, ErrNotFound
	}
	return t, err
}

func (p *PostgresStore) UpsertSiteAccount(ctx context.Context, acc SiteAccount) (SiteAccount, error) {
	err := p.db.QueryRowContext(ctx, `
		INSERT INTO site_accounts (candidate_id, domain, username, secret_enc, session_enc)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (candidate_id, domain) DO UPDATE
		SET username = EXCLUDED.username, secret_enc = EXCLUDED.secret_enc, session_enc = EXCLUDED.session_enc
		RETURNING id`,
		acc.CandidateID, acc.Domain, acc.Username, acc.SecretEnc, acc.SessionEnc).Scan(&acc.ID)
	return acc, err
}

func (p *PostgresStore) GetSiteAccount(ctx context.Context, candidateID int64, domain string) (*SiteAccount, error) {
	var acc SiteAccount
	err := p.db.QueryRowContext(ctx,
		`SELECT id, candidate_id, domain, username, secret_enc, session_enc FROM site_accounts WHERE candidate_id = $1 AND domain = $2`,
		candidateID, domain).Scan(&acc.ID, &acc.CandidateID, &acc.Domain, &acc.Username, &acc.SecretEnc, &acc.SessionEnc)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &acc, err
}

func (p *PostgresStore) RecordLLMUsage(ctx context.Context, provider, model, purpose string, tokensIn, tokensOut int, costUSD float64) error {
	_, err := p.db.ExecContext(ctx,
		`INSERT INTO llm_usage_ledger (provider, model, purpose, tokens_in, tokens_out, cost_usd) VALUES ($1,$2,$3,$4,$5,$6)`,
		provider, model, purpose, tokensIn, tokensOut, costUSD)
	return err
}

func (p *PostgresStore) GetTodayLLMSpendUSD(ctx context.Context) (float64, error) {
	var total float64
	err := p.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(cost_usd), 0) FROM llm_usage_ledger WHERE usage_date = CURRENT_DATE`).Scan(&total)
	return total, err
}

func (p *PostgresStore) CountTodaySubmits(ctx context.Context, candidateID int64) (int, error) {
	var count int
	err := p.db.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM applications
		WHERE candidate_id = $1 AND (submit_intent_at::date = CURRENT_DATE OR applied_at::date = CURRENT_DATE)`,
		candidateID).Scan(&count)
	return count, err
}

func (p *PostgresStore) CountCompanySubmits30d(ctx context.Context, candidateID, companyID int64) (int, error) {
	var count int
	err := p.db.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM applications a
		JOIN job_groups jg ON jg.id = a.job_group_id
		WHERE a.candidate_id = $1 AND jg.company_id = $2
		  AND (a.submit_intent_at >= now() - interval '30 days' OR a.applied_at >= now() - interval '30 days')`,
		candidateID, companyID).Scan(&count)
	return count, err
}

func (p *PostgresStore) RecordAdapterReview(ctx context.Context, atsType string, appID int64, hadCorrections, failed bool) error {
	_, err := p.db.ExecContext(ctx,
		`INSERT INTO adapter_reviews (ats_type, application_id, had_corrections, failed) VALUES ($1,$2,$3,$4)`,
		atsType, appID, hadCorrections, failed)
	return err
}

func (p *PostgresStore) GetAdapterCleanStreak(ctx context.Context, atsType string) (int, int, error) {
	rows, err := p.db.QueryContext(ctx,
		`SELECT had_corrections, failed FROM adapter_reviews WHERE LOWER(ats_type) = LOWER($1) ORDER BY reviewed_at DESC LIMIT 50`, atsType)
	if err != nil {
		return 0, 0, err
	}
	defer rows.Close()
	clean, failures := 0, 0
	countingClean, countingFail := true, true
	for rows.Next() {
		var corr, fail bool
		if err := rows.Scan(&corr, &fail); err != nil {
			break
		}
		if countingClean {
			if !corr && !fail {
				clean++
			} else {
				countingClean = false
			}
		}
		if countingFail {
			if fail {
				failures++
			} else {
				countingFail = false
			}
		}
	}
	return clean, failures, nil
}

func (p *PostgresStore) GetOverviewStats(ctx context.Context, candidateID int64, paused bool) (OverviewStats, error) {
	stats := OverviewStats{
		StatusCounts:        make(map[string]int),
		AdapterCleanStreaks: make(map[string]int),
		SystemPaused:        paused,
	}
	_ = p.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM job_postings`).Scan(&stats.TotalJobsDiscovered)
	_ = p.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM manual_tasks WHERE resolved_at IS NULL`).Scan(&stats.PendingManualTasks)
	stats.LLMSpendTodayUSD, _ = p.GetTodayLLMSpendUSD(ctx)
	stats.SubmitsToday, _ = p.CountTodaySubmits(ctx, candidateID)

	rows, err := p.db.QueryContext(ctx, `SELECT status, COUNT(*) FROM applications WHERE candidate_id = $1 GROUP BY status`, candidateID)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var st string
			var cnt int
			if rows.Scan(&st, &cnt) == nil {
				stats.StatusCounts[st] = cnt
				switch st {
				case StatusShortlisted, StatusReady:
					stats.ShortlistedCount += cnt
				case StatusApplied, StatusInterview:
					stats.AppliedVerifiedCount += cnt
				case StatusUnconfirmed:
					stats.UnconfirmedCount += cnt
				case StatusAwaitingApproval:
					stats.AwaitingApproval += cnt
				}
			}
		}
	}
	for _, ats := range []string{"greenhouse", "lever", "ashby", "workday", "mock"} {
		clean, _, _ := p.GetAdapterCleanStreak(ctx, ats)
		stats.AdapterCleanStreaks[ats] = clean
	}
	return stats, nil
}

func (p *PostgresStore) WipeAll(ctx context.Context) error {
	_, err := p.db.ExecContext(ctx, `
		TRUNCATE TABLE adapter_reviews, llm_usage_ledger, site_accounts, manual_tasks, evidence,
		               application_events, application_answers, approved_answers, applications,
		               match_results, job_postings, job_groups, companies, resumes, candidate_facts, candidates
		RESTART IDENTITY CASCADE`)
	return err
}

func (p *PostgresStore) Close() error { return p.db.Close() }
