package discovery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"math/rand"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"jobber/internal/config"
	"jobber/internal/dedup"
	"jobber/internal/matching"
	"jobber/internal/store"
)

var htmlTagRe = regexp.MustCompile(`<[^>]+>`)

// DiscoveredJob is the normalized shape produced by every source connector (Section 7.1 #3).
type DiscoveredJob struct {
	CompanyName   string
	ATSType       string
	BoardToken    string
	CompanyPolicy string
	Source        string
	ExternalID    string
	Title         string
	Description   string
	PostingURL    string
	ApplyURL      string
	Location      string
	WorkMode      string
	ExpMin        *float64
	ExpMax        *float64
}

type cacheHeader struct {
	ETag         string
	LastModified string
}

type Service struct {
	repo   store.Repository
	client *http.Client

	mu          sync.Mutex
	httpCache   map[string]cacheHeader
	hostLastHit map[string]time.Time
	pausedUntil map[string]time.Time
}

func NewService(repo store.Repository) *Service {
	return &Service{
		repo:        repo,
		client:      &http.Client{Timeout: 20 * time.Second},
		httpCache:   make(map[string]cacheHeader),
		hostLastHit: make(map[string]time.Time),
		pausedUntil: make(map[string]time.Time),
	}
}

type SyncSummary struct {
	FetchedSources int      `json:"fetched_sources"`
	NewOrUpdated   int      `json:"new_or_updated"`
	ClosedPostings int      `json:"closed_postings"`
	Shortlisted    int      `json:"shortlisted"`
	UncertainDedup int      `json:"uncertain_dedup"`
	Errors         []string `json:"errors,omitempty"`
}

// RunWatchlistSync polls all enabled watchlist boards (Greenhouse, Lever, Ashby, Mock ATS)
// respecting per-host rate limits, conditional requests, and Section 14 backoff/pause rules.
func (s *Service) RunWatchlistSync(ctx context.Context, cfg *config.AppConfig, candidateID int64) (SyncSummary, error) {
	var sum SyncSummary
	for _, w := range cfg.Rules.Watchlist {
		if !w.Enabled {
			continue
		}
		sum.FetchedSources++
		var jobs []DiscoveredJob
		var notModified bool
		var err error

		switch strings.ToLower(w.ATSType) {
		case "greenhouse":
			jobs, notModified, err = s.fetchGreenhouse(ctx, w)
		case "lever":
			jobs, notModified, err = s.fetchLever(ctx, w)
		case "ashby":
			jobs, notModified, err = s.fetchAshby(ctx, w)
		case "mock":
			jobs, notModified, err = s.fetchMockATS(ctx, w)
		default:
			err = fmt.Errorf("unsupported ats_type '%s' for %s", w.ATSType, w.Name)
		}

		if err != nil {
			sum.Errors = append(sum.Errors, fmt.Sprintf("%s (%s): %v", w.Name, w.ATSType, err))
			continue
		}
		if notModified {
			continue
		}

		sourceKey := strings.ToLower(w.ATSType) + ":" + strings.ToLower(w.BoardToken)
		activeIDs := make(map[string]bool, len(jobs))
		for _, dj := range jobs {
			dj.Source = sourceKey
			activeIDs[dj.ExternalID] = true
			shortlisted, uncertain, err := s.IngestDiscoveredJob(ctx, cfg, candidateID, dj)
			if err != nil {
				sum.Errors = append(sum.Errors, err.Error())
				continue
			}
			sum.NewOrUpdated++
			if shortlisted {
				sum.Shortlisted++
			}
			if uncertain {
				sum.UncertainDedup++
			}
		}

		// Section 7.1 #4: "Mark postings closed when they disappear."
		closed, _ := s.repo.MarkMissingPostingsClosed(ctx, sourceKey, activeIDs)
		sum.ClosedPostings += closed
	}
	return sum, nil
}

// IngestDiscoveredJob performs 3-tier deduplication (Section 7.2), normalizes & stores the posting,
// computes the deterministic match score (Section 7.3), and auto-shortlists if above shortlist_min_score.
func (s *Service) IngestDiscoveredJob(ctx context.Context, cfg *config.AppConfig, candidateID int64, dj DiscoveredJob) (shortlisted bool, uncertain bool, err error) {
	normComp := dedup.NormalizeCompany(dj.CompanyName)
	if normComp == "" {
		normComp = "unknown-company"
	}
	pol := dj.CompanyPolicy
	if pol == "" {
		pol = "assisted"
	}
	comp, err := s.repo.UpsertCompany(ctx, store.Company{
		Name:       dj.CompanyName,
		NormName:   normComp,
		ATSType:    dj.ATSType,
		BoardToken: dj.BoardToken,
		Policy:     pol,
	})
	if err != nil {
		return false, false, err
	}

	canonApply := dedup.CanonicalURL(dj.ApplyURL)
	if canonApply == "" {
		canonApply = dedup.CanonicalURL(dj.PostingURL)
	}

	// Tier 2 & Tier 3 Deduplication across existing postings
	existingPostings, _ := s.repo.ListJobPostings(ctx)
	var matchedGroupID int64
	for _, ex := range existingPostings {
		// Tier 1: exact (source, external_id)
		if ex.Source == dj.Source && ex.ExternalID == dj.ExternalID {
			matchedGroupID = ex.JobGroupID
			break
		}
		// Tier 2: exact canonical apply URL
		exCanon := dedup.CanonicalURL(ex.ApplyURL)
		if exCanon == "" {
			exCanon = dedup.CanonicalURL(ex.PostingURL)
		}
		if canonApply != "" && canonApply == exCanon {
			matchedGroupID = ex.JobGroupID
			break
		}
		// Tier 3: fuzzy company + location + title + description similarity
		fz := dedup.ComparePostings(dj.CompanyName, dj.Location, dj.Title, dj.Description,
			ex.CompanyName, ex.Location, ex.Title, ex.Description)
		if fz == dedup.FuzzySameRole {
			matchedGroupID = ex.JobGroupID
			break
		}
		if fz == dedup.FuzzyUncertain {
			uncertain = true
		}
	}

	if matchedGroupID == 0 {
		grp, err := s.repo.GetOrCreateJobGroup(ctx, comp.ID, dedup.NormalizeTitle(dj.Title), dj.Location)
		if err != nil {
			return false, uncertain, err
		}
		matchedGroupID = grp.ID
	}

	workMode := dj.WorkMode
	if workMode == "" {
		workMode = inferWorkMode(dj.Title + " " + dj.Location + " " + dj.Description)
	}

	jp, err := s.repo.UpsertJobPosting(ctx, store.JobPosting{
		JobGroupID:    matchedGroupID,
		CompanyName:   comp.Name,
		CompanyPolicy: comp.Policy,
		Source:        dj.Source,
		ExternalID:    dj.ExternalID,
		Title:         dj.Title,
		Description:   dj.Description,
		DescHash:      dedup.HashDescription(dj.Description),
		PostingURL:    dj.PostingURL,
		ApplyURL:      dj.ApplyURL,
		Location:      dj.Location,
		WorkMode:      workMode,
		ExpMin:        dj.ExpMin,
		ExpMax:        dj.ExpMax,
	})
	if err != nil {
		return false, uncertain, err
	}
	jp.CompanyName = comp.Name
	jp.CompanyPolicy = comp.Policy

	existingApp, _ := s.repo.GetApplicationByGroup(ctx, candidateID, matchedGroupID)
	alreadyApplied := existingApp != nil && (existingApp.Status == store.StatusApplied || existingApp.SubmitIntentAt != nil)

	mr := matching.Score(jp, cfg, alreadyApplied)
	mr.CandidateID = candidateID
	mr.JobPostingID = jp.ID
	_, _ = s.repo.UpsertMatchResult(ctx, mr)

	// Auto-create application record in 'shortlisted' when score >= shortlist_min_score and not yet tracked
	if mr.PassedFilters && mr.Score >= cfg.Rules.Automation.ShortlistMinScore && existingApp == nil {
		app, err := s.repo.CreateApplication(ctx, store.Application{
			CandidateID:  candidateID,
			JobGroupID:   matchedGroupID,
			JobPostingID: jp.ID,
			Status:       store.StatusShortlisted,
			ATSType:      dj.ATSType,
		})
		if err == nil {
			shortlisted = true
			_ = s.repo.AppendEvent(ctx, app.ID, "shortlisted", map[string]any{
				"score":       mr.Score,
				"explanation": mr.Explanation,
			})
			if uncertain {
				_, _ = s.repo.CreateManualTask(ctx, store.ManualTask{
					ApplicationID: app.ID,
					Reason:        "uncertain_dedup",
					Prompt:        fmt.Sprintf("Verify fuzzy duplicate check for '%s' at %s before applying.", jp.Title, comp.Name),
				})
			}
		}
	}
	return shortlisted, uncertain, nil
}

// ParseJobAlertEmail parses incoming LinkedIn, Indeed, Naukri, or Wellfound alert emails into DiscoveredJob items
// (Decision D1: "Discover through their email alerts; you apply by hand with prepared answers").
func ParseJobAlertEmail(sender, subject, body string) []DiscoveredJob {
	sl := strings.ToLower(sender + " " + subject)
	platform := "email_alert"
	switch {
	case strings.Contains(sl, "linkedin"):
		platform = "linkedin_alert"
	case strings.Contains(sl, "indeed"):
		platform = "indeed_alert"
	case strings.Contains(sl, "naukri"):
		platform = "naukri_alert"
	case strings.Contains(sl, "wellfound") || strings.Contains(sl, "angellist"):
		platform = "wellfound_alert"
	}

	// Structured line pattern: "Title | Company | Location | https://..."
	var out []DiscoveredJob
	urlRe := regexp.MustCompile(`https?://[^\s<>"]+`)
	lines := strings.Split(body, "\n")
	for i, rawLine := range lines {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if parts := strings.Split(line, "|"); len(parts) >= 4 {
			u := strings.TrimSpace(parts[3])
			if strings.HasPrefix(u, "http") {
				canon := dedup.CanonicalURL(u)
				out = append(out, DiscoveredJob{
					CompanyName:   strings.TrimSpace(parts[1]),
					ATSType:       "manual_portal",
					CompanyPolicy: "manual",
					Source:        platform,
					ExternalID:    dedup.HashDescription(canon)[:16],
					Title:         strings.TrimSpace(parts[0]),
					Location:      strings.TrimSpace(parts[2]),
					PostingURL:    u,
					ApplyURL:      u,
					Description:   subject + " - " + line,
				})
				continue
			}
		}
		// Fallback URL extraction from standard job alert emails
		urls := urlRe.FindAllString(line, -1)
		for _, u := range urls {
			ul := strings.ToLower(u)
			if strings.Contains(ul, "/jobs/view/") || strings.Contains(ul, "viewjob") ||
				strings.Contains(ul, "job-listings") || strings.Contains(ul, "boards.greenhouse.io") ||
				strings.Contains(ul, "jobs.lever.co") || strings.Contains(ul, "jobs.ashbyhq.com") {
				title := subject
				company := "Alert Employer"
				if i > 0 && strings.TrimSpace(lines[i-1]) != "" {
					title = strings.TrimSpace(lines[i-1])
				}
				canon := dedup.CanonicalURL(u)
				out = append(out, DiscoveredJob{
					CompanyName:   company,
					ATSType:       "manual_portal",
					CompanyPolicy: "manual",
					Source:        platform,
					ExternalID:    dedup.HashDescription(canon)[:16],
					Title:         title,
					PostingURL:    u,
					ApplyURL:      u,
					Description:   body,
				})
			}
		}
	}
	return out
}

// --- Public ATS Connectors (Greenhouse, Lever, Ashby, Mock ATS) ---

func (s *Service) fetchGreenhouse(ctx context.Context, w config.WatchlistEntry) ([]DiscoveredJob, bool, error) {
	base := w.BaseURL
	if base == "" {
		base = "https://boards-api.greenhouse.io"
	}
	endpoint := fmt.Sprintf("%s/v1/boards/%s/jobs?content=true", strings.TrimRight(base, "/"), w.BoardToken)
	body, notMod, err := s.doPoliteGET(ctx, endpoint)
	if err != nil || notMod {
		return nil, notMod, err
	}
	var payload struct {
		Jobs []struct {
			ID          int64  `json:"id"`
			Title       string `json:"title"`
			AbsoluteURL string `json:"absolute_url"`
			Content     string `json:"content"`
			Location    struct {
				Name string `json:"name"`
			} `json:"location"`
		} `json:"jobs"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, false, err
	}
	out := make([]DiscoveredJob, 0, len(payload.Jobs))
	for _, j := range payload.Jobs {
		cleanDesc := stripHTML(html.UnescapeString(j.Content))
		out = append(out, DiscoveredJob{
			CompanyName:   w.Name,
			ATSType:       "greenhouse",
			BoardToken:    w.BoardToken,
			CompanyPolicy: w.Policy,
			ExternalID:    strconv.FormatInt(j.ID, 10),
			Title:         j.Title,
			Description:   cleanDesc,
			PostingURL:    j.AbsoluteURL,
			ApplyURL:      j.AbsoluteURL,
			Location:      j.Location.Name,
		})
	}
	return out, false, nil
}

func (s *Service) fetchLever(ctx context.Context, w config.WatchlistEntry) ([]DiscoveredJob, bool, error) {
	base := w.BaseURL
	if base == "" {
		base = "https://api.lever.co"
	}
	endpoint := fmt.Sprintf("%s/v0/postings/%s?mode=json", strings.TrimRight(base, "/"), w.BoardToken)
	body, notMod, err := s.doPoliteGET(ctx, endpoint)
	if err != nil || notMod {
		return nil, notMod, err
	}
	var postings []struct {
		ID               string `json:"id"`
		Text             string `json:"text"`
		HostedURL        string `json:"hostedUrl"`
		ApplyURL         string `json:"applyUrl"`
		DescriptionPlain string `json:"descriptionPlain"`
		WorkplaceType    string `json:"workplaceType"`
		Categories       struct {
			Location string `json:"location"`
		} `json:"categories"`
	}
	if err := json.Unmarshal(body, &postings); err != nil {
		return nil, false, err
	}
	out := make([]DiscoveredJob, 0, len(postings))
	for _, p := range postings {
		applyURL := p.ApplyURL
		if applyURL == "" {
			applyURL = p.HostedURL
		}
		out = append(out, DiscoveredJob{
			CompanyName:   w.Name,
			ATSType:       "lever",
			BoardToken:    w.BoardToken,
			CompanyPolicy: w.Policy,
			ExternalID:    p.ID,
			Title:         p.Text,
			Description:   p.DescriptionPlain,
			PostingURL:    p.HostedURL,
			ApplyURL:      applyURL,
			Location:      p.Categories.Location,
			WorkMode:      strings.ToLower(p.WorkplaceType),
		})
	}
	return out, false, nil
}

func (s *Service) fetchAshby(ctx context.Context, w config.WatchlistEntry) ([]DiscoveredJob, bool, error) {
	base := w.BaseURL
	if base == "" {
		base = "https://api.ashbyhq.com"
	}
	endpoint := fmt.Sprintf("%s/posting-api/job-board/%s", strings.TrimRight(base, "/"), w.BoardToken)
	body, notMod, err := s.doPoliteGET(ctx, endpoint)
	if err != nil || notMod {
		return nil, notMod, err
	}
	var payload struct {
		Jobs []struct {
			ID               string `json:"id"`
			Title            string `json:"title"`
			Location         string `json:"location"`
			WorkplaceType    string `json:"workplaceType"`
			IsRemote         bool   `json:"isRemote"`
			DescriptionPlain string `json:"descriptionPlain"`
			JobURL           string `json:"jobUrl"`
			ApplyURL         string `json:"applyUrl"`
		} `json:"jobs"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, false, err
	}
	out := make([]DiscoveredJob, 0, len(payload.Jobs))
	for _, j := range payload.Jobs {
		wm := strings.ToLower(j.WorkplaceType)
		if wm == "" && j.IsRemote {
			wm = "remote"
		}
		applyURL := j.ApplyURL
		if applyURL == "" {
			applyURL = j.JobURL
		}
		out = append(out, DiscoveredJob{
			CompanyName:   w.Name,
			ATSType:       "ashby",
			BoardToken:    w.BoardToken,
			CompanyPolicy: w.Policy,
			ExternalID:    j.ID,
			Title:         j.Title,
			Description:   j.DescriptionPlain,
			PostingURL:    j.JobURL,
			ApplyURL:      applyURL,
			Location:      j.Location,
			WorkMode:      wm,
		})
	}
	return out, false, nil
}

func (s *Service) fetchMockATS(ctx context.Context, w config.WatchlistEntry) ([]DiscoveredJob, bool, error) {
	base := w.BaseURL
	if base == "" {
		base = "http://127.0.0.1:8095"
	}
	endpoint := fmt.Sprintf("%s/api/boards/%s/jobs", strings.TrimRight(base, "/"), w.BoardToken)
	body, notMod, err := s.doPoliteGET(ctx, endpoint)
	if err != nil || notMod {
		return nil, notMod, err
	}
	var payload struct {
		Jobs []struct {
			ID          string   `json:"id"`
			Title       string   `json:"title"`
			Description string   `json:"description"`
			Location    string   `json:"location"`
			WorkMode    string   `json:"work_mode"`
			PostingURL  string   `json:"posting_url"`
			ApplyURL    string   `json:"apply_url"`
			ExpMin      *float64 `json:"exp_min,omitempty"`
			ExpMax      *float64 `json:"exp_max,omitempty"`
		} `json:"jobs"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, false, err
	}
	out := make([]DiscoveredJob, 0, len(payload.Jobs))
	for _, j := range payload.Jobs {
		out = append(out, DiscoveredJob{
			CompanyName:   w.Name,
			ATSType:       "mock",
			BoardToken:    w.BoardToken,
			CompanyPolicy: w.Policy,
			ExternalID:    j.ID,
			Title:         j.Title,
			Description:   j.Description,
			PostingURL:    j.PostingURL,
			ApplyURL:      j.ApplyURL,
			Location:      j.Location,
			WorkMode:      j.WorkMode,
			ExpMin:        j.ExpMin,
			ExpMax:        j.ExpMax,
		})
	}
	return out, false, nil
}

// doPoliteGET implements Section 7.1 & Section 14:
// - Per-host rate limiting (min 1s spacing)
// - Conditional requests (If-None-Match / If-Modified-Since)
// - Exponential backoff with jitter (max 5 attempts) on network/5xx errors
// - Immediate domain pause on HTTP 429 or block response (never attempts to work around it!)
func (s *Service) doPoliteGET(ctx context.Context, endpoint string) ([]byte, bool, error) {
	reqSample, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, false, err
	}
	host := strings.ToLower(reqSample.URL.Host)

	s.mu.Lock()
	if until, paused := s.pausedUntil[host]; paused && time.Now().Before(until) {
		s.mu.Unlock()
		return nil, false, fmt.Errorf("domain %s is paused until %s after HTTP 429/rate-limit", host, until.Format(time.RFC3339))
	}
	if last, ok := s.hostLastHit[host]; ok && host != "127.0.0.1:8095" && !strings.HasPrefix(host, "127.0.0.1:") {
		if wait := time.Second - time.Since(last); wait > 0 {
			time.Sleep(wait)
		}
	}
	s.hostLastHit[host] = time.Now()
	cached := s.httpCache[endpoint]
	s.mu.Unlock()

	var lastErr error
	for attempt := 0; attempt < 5; attempt++ {
		if attempt > 0 {
			backoff := time.Duration(1<<uint(attempt-1))*300*time.Millisecond + time.Duration(rand.Intn(200))*time.Millisecond
			select {
			case <-ctx.Done():
				return nil, false, ctx.Err()
			case <-time.After(backoff):
			}
		}

		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", "JobberPersonalAssistant/1.0 (+local-single-user)")
		if cached.ETag != "" {
			req.Header.Set("If-None-Match", cached.ETag)
		}
		if cached.LastModified != "" {
			req.Header.Set("If-Modified-Since", cached.LastModified)
		}

		resp, err := s.client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 10<<20))
		_ = resp.Body.Close()
		if readErr != nil {
			lastErr = readErr
			continue
		}

		if resp.StatusCode == http.StatusNotModified {
			return nil, true, nil
		}
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusForbidden {
			// Section 14: "429 or block page -> Pause that domain; do not work around it"
			s.mu.Lock()
			s.pausedUntil[host] = time.Now().Add(1 * time.Hour)
			s.mu.Unlock()
			return nil, false, fmt.Errorf("HTTP %d from %s: domain paused for 1h per Section 14 policy", resp.StatusCode, host)
		}
		if resp.StatusCode >= 500 {
			lastErr = fmt.Errorf("HTTP %d server error", resp.StatusCode)
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, false, fmt.Errorf("unexpected HTTP %d", resp.StatusCode)
		}

		s.mu.Lock()
		s.httpCache[endpoint] = cacheHeader{
			ETag:         resp.Header.Get("ETag"),
			LastModified: resp.Header.Get("Last-Modified"),
		}
		s.mu.Unlock()
		return body, false, nil
	}
	if lastErr == nil {
		lastErr = errors.New("max retries exceeded")
	}
	return nil, false, lastErr
}

func stripHTML(in string) string {
	s := htmlTagRe.ReplaceAllString(in, " ")
	return strings.Join(strings.Fields(s), " ")
}

func inferWorkMode(text string) string {
	tl := strings.ToLower(text)
	switch {
	case strings.Contains(tl, "hybrid"):
		return "hybrid"
	case strings.Contains(tl, "remote"):
		return "remote"
	case strings.Contains(tl, "on-site") || strings.Contains(tl, "onsite") || strings.Contains(tl, "in-office"):
		return "onsite"
	default:
		return ""
	}
}
