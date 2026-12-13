package profile

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"jobber/internal/config"
	"jobber/internal/store"
)

type Service struct {
	repo store.Repository
}

func NewService(repo store.Repository) *Service {
	return &Service{repo: repo}
}

// SyncFromConfig persists the candidate record and every NON-NULL fact from config/profile.yaml
// as source="user", verified=true. Any field that is `null` in YAML is intentionally omitted
// so the Question Engine escalates it to the Manual Queue instead of guessing (Section 6).
func (s *Service) SyncFromConfig(ctx context.Context, cfg *config.AppConfig) (store.Candidate, error) {
	p := cfg.Profile.Candidate
	cfgBytes, err := json.Marshal(p)
	if err != nil {
		return store.Candidate{}, err
	}
	cand, err := s.repo.UpsertCandidate(ctx, p.Name, cfgBytes)
	if err != nil {
		return store.Candidate{}, err
	}

	put := func(key string, val any) error {
		b, err := json.Marshal(val)
		if err != nil {
			return err
		}
		_, err = s.repo.UpsertFact(ctx, cand.ID, key, b, "user", true)
		return err
	}

	if strings.TrimSpace(p.Name) != "" {
		_ = put("full_name", p.Name)
		parts := strings.Fields(p.Name)
		if len(parts) > 0 {
			_ = put("first_name", parts[0])
		}
		if len(parts) > 1 {
			_ = put("last_name", strings.Join(parts[1:], " "))
		}
	}
	if strings.TrimSpace(p.Email) != "" {
		_ = put("email", p.Email)
	}
	if strings.TrimSpace(p.Phone) != "" {
		_ = put("phone", p.Phone)
	}
	if strings.TrimSpace(p.Location) != "" {
		_ = put("location", p.Location)
	}
	if p.LinkedInURL != nil && strings.TrimSpace(*p.LinkedInURL) != "" {
		_ = put("linkedin_url", *p.LinkedInURL)
	}
	if p.GitHubURL != nil && strings.TrimSpace(*p.GitHubURL) != "" {
		_ = put("github_url", *p.GitHubURL)
	}
	if p.PortfolioURL != nil && strings.TrimSpace(*p.PortfolioURL) != "" {
		_ = put("portfolio_url", *p.PortfolioURL)
	}
	if p.TotalExperienceYears != nil {
		_ = put("total_experience_years", *p.TotalExperienceYears)
	}
	if strings.TrimSpace(p.CurrentTitle) != "" {
		_ = put("current_title", p.CurrentTitle)
	}
	if p.CurrentCompany != nil && strings.TrimSpace(*p.CurrentCompany) != "" {
		_ = put("current_company", *p.CurrentCompany)
	}
	if p.HighestDegree != nil && strings.TrimSpace(*p.HighestDegree) != "" {
		_ = put("highest_degree", *p.HighestDegree)
	}
	if p.NoticePeriodDays != nil {
		_ = put("notice_period_days", *p.NoticePeriodDays)
	}
	if p.Compensation.CurrentCTC != nil {
		_ = put("compensation.current_ctc", map[string]any{
			"amount":   *p.Compensation.CurrentCTC,
			"currency": p.Compensation.Currency,
		})
	}
	if p.Compensation.ExpectedCTC != nil {
		_ = put("compensation.expected_ctc", map[string]any{
			"amount":   *p.Compensation.ExpectedCTC,
			"currency": p.Compensation.Currency,
		})
	}
	for _, sk := range p.Skills {
		nameNorm := strings.ToLower(strings.TrimSpace(sk.Name))
		if nameNorm == "" {
			continue
		}
		_ = put("skill.present."+nameNorm, sk.Name)
		// Only record skill years if explicitly non-null!
		if sk.Years != nil {
			_ = put("skill.years."+nameNorm, *sk.Years)
		}
	}
	for country, wa := range p.WorkAuthorization {
		cNorm := strings.ToUpper(strings.TrimSpace(country))
		if wa.Authorized != nil {
			_ = put("work_auth."+cNorm+".authorized", *wa.Authorized)
		}
		if wa.NeedsSponsorship != nil {
			_ = put("work_auth."+cNorm+".needs_sponsorship", *wa.NeedsSponsorship)
		}
	}
	for _, st := range p.ProjectStories {
		if st.Verified && st.ID != "" {
			_ = put("story."+st.ID, st)
		}
	}

	// Register default resume if file exists on disk
	if p.DefaultResume.FilePath != "" {
		if b, err := os.ReadFile(p.DefaultResume.FilePath); err == nil {
			sum := sha256.Sum256(b)
			label := p.DefaultResume.Label
			if label == "" {
				label = "Primary"
			}
			_, _ = s.repo.UpsertResume(ctx, cand.ID, label, p.DefaultResume.FilePath, hex.EncodeToString(sum[:]))
		}
	}

	return cand, nil
}

// ImportResume registers a PDF/DOCX resume by SHA-256 hash and optionally ingests extracted unverified facts.
func (s *Service) ImportResume(ctx context.Context, candidateID int64, label, filePath string, extractedFacts map[string]any) (store.Resume, error) {
	b, err := os.ReadFile(filePath)
	if err != nil {
		return store.Resume{}, fmt.Errorf("read resume %s: %w", filePath, err)
	}
	sum := sha256.Sum256(b)
	hashHex := hex.EncodeToString(sum[:])
	if label == "" {
		label = "Imported Resume"
	}
	res, err := s.repo.UpsertResume(ctx, candidateID, label, filePath, hashHex)
	if err != nil {
		return store.Resume{}, err
	}
	for k, v := range extractedFacts {
		if v == nil {
			continue
		}
		vb, err := json.Marshal(v)
		if err == nil {
			// source="resume", verified=false until reviewed by user (user overrides always win in store)
			_, _ = s.repo.UpsertFact(ctx, candidateID, k, vb, "resume", false)
		}
	}
	return res, nil
}
