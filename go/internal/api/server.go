package api

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"jobber/internal/config"
	"jobber/internal/discovery"
	"jobber/internal/export"
	"jobber/internal/policy"
	"jobber/internal/profile"
	"jobber/internal/qa"
	"jobber/internal/store"
	"jobber/internal/workflow"
)

type Server struct {
	cfg       *config.AppConfig
	repo      store.Repository
	profSvc   *profile.Service
	discSvc   *discovery.Service
	pol       *policy.Engine
	qaEng     *qa.Engine
	orch      *workflow.Orchestrator
	webDir    string
}

func NewServer(
	cfg *config.AppConfig,
	repo store.Repository,
	profSvc *profile.Service,
	discSvc *discovery.Service,
	pol *policy.Engine,
	qaEng *qa.Engine,
	orch *workflow.Orchestrator,
) *Server {
	webDir := "web"
	if _, err := os.Stat(webDir); err != nil {
		if _, err2 := os.Stat(filepath.Join("..", "web")); err2 == nil {
			webDir = filepath.Join("..", "web")
		}
	}
	return &Server{
		cfg:     cfg,
		repo:    repo,
		profSvc: profSvc,
		discSvc: discSvc,
		pol:     pol,
		qaEng:   qaEng,
		orch:    orch,
		webDir:  webDir,
	}
}

// ValidateLocalhostBind ensures Section 12 security: "Bind to localhost and require a login token."
func ValidateLocalhostBind(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid bind address '%s': %w", addr, err)
	}
	if host != "127.0.0.1" && host != "localhost" && host != "::1" {
		return fmt.Errorf("refusing non-localhost bind '%s' (Section 12 requires binding strictly to localhost)", addr)
	}
	return nil
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// Unauthenticated static shell for single-user localhost dashboard UI (all API data calls require login token!)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" && r.URL.Path != "/index.html" {
			http.NotFound(w, r)
			return
		}
		http.ServeFile(w, r, filepath.Join(s.webDir, "index.html"))
	})
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "paused": s.pol.IsPaused()})
	})

	// Authenticated Section 12 Control Plane Routes
	mux.HandleFunc("/overview", s.auth(s.handleOverview))
	mux.HandleFunc("/profile", s.auth(s.handleProfile))
	mux.HandleFunc("/jobs", s.auth(s.handleJobs))
	mux.HandleFunc("/jobs/", s.auth(s.handleJobAction))
	mux.HandleFunc("/applications", s.auth(s.handleApplications))
	mux.HandleFunc("/applications/", s.auth(s.handleApplicationByID))
	mux.HandleFunc("/tasks", s.auth(s.handleTasks))
	mux.HandleFunc("/tasks/", s.auth(s.handleTaskResolve))
	mux.HandleFunc("/config", s.auth(s.handleConfig))
	mux.HandleFunc("/export", s.auth(s.handleExport))
	mux.HandleFunc("/control/pause", s.auth(s.handlePause))
	mux.HandleFunc("/control/resume", s.auth(s.handleResume))
	mux.HandleFunc("/discovery/run", s.auth(s.handleRunDiscovery))
	mux.HandleFunc("/alerts/ingest", s.auth(s.handleIngestAlert))

	return mux
}

func (s *Server) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		expected := s.cfg.Env.AuthToken
		provided := strings.TrimSpace(r.Header.Get("X-Jobber-Token"))
		if provided == "" {
			authz := strings.TrimSpace(r.Header.Get("Authorization"))
			if strings.HasPrefix(strings.ToLower(authz), "bearer ") {
				provided = strings.TrimSpace(authz[7:])
			}
		}
		if expected == "" || subtle.ConstantTimeCompare([]byte(provided), []byte(expected)) != 1 {
			writeError(w, http.StatusUnauthorized, "unauthorized: valid Bearer or X-Jobber-Token required")
			return
		}
		next(w, r)
	}
}

func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request) {
	cand, err := s.repo.GetPrimaryCandidate(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	stats, err := s.repo.GetOverviewStats(r.Context(), cand.ID, s.pol.IsPaused())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, stats)
}

func (s *Server) handleProfile(w http.ResponseWriter, r *http.Request) {
	cand, err := s.repo.GetPrimaryCandidate(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	facts, _ := s.repo.ListFacts(r.Context(), cand.ID)
	resumes, _ := s.repo.ListResumes(r.Context(), cand.ID)
	approved, _ := s.repo.ListApprovedAnswers(r.Context(), cand.ID)
	writeJSON(w, http.StatusOK, map[string]any{
		"candidate":        cand,
		"facts":            facts,
		"resumes":          resumes,
		"approved_answers": approved,
		"null_fields":      s.cfg.NullFields(),
	})
}

func (s *Server) handleJobs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "GET required")
		return
	}
	cand, err := s.repo.GetPrimaryCandidate(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	minScore, _ := strconv.Atoi(r.URL.Query().Get("min_score"))
	filter := store.JobFilter{
		MinScore: minScore,
		Status:   strings.TrimSpace(r.URL.Query().Get("status")),
		Source:   strings.TrimSpace(r.URL.Query().Get("source")),
	}
	jobs, err := s.repo.ListScoredJobs(r.Context(), cand.ID, filter)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, jobs)
}

func (s *Server) handleJobAction(w http.ResponseWriter, r *http.Request) {
	// POST /jobs/{id}/apply
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) != 3 || parts[2] != "apply" || r.Method != http.MethodPost {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	postingID, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid job posting id")
		return
	}
	cand, err := s.repo.GetPrimaryCandidate(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	jp, err := s.repo.GetJobPosting(r.Context(), postingID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	app, _ := s.repo.GetApplicationByGroup(r.Context(), cand.ID, jp.JobGroupID)
	if app == nil {
		ats := strings.Split(jp.Source, ":")[0]
		created, err := s.repo.CreateApplication(r.Context(), store.Application{
			CandidateID:  cand.ID,
			JobGroupID:   jp.JobGroupID,
			JobPostingID: jp.ID,
			Status:       store.StatusShortlisted,
			ATSType:      ats,
		})
		if err != nil {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		app = &created
	}
	detail, err := s.orch.StartOrAdvance(r.Context(), app.ID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (s *Server) handleApplications(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "GET required")
		return
	}
	var f store.ApplicationFilter
	f.Company = strings.TrimSpace(r.URL.Query().Get("company"))
	if fromStr := r.URL.Query().Get("from"); fromStr != "" {
		if t, err := time.Parse("2006-01-02", fromStr); err == nil {
			f.From = &t
		}
	}
	if toStr := r.URL.Query().Get("to"); toStr != "" {
		if t, err := time.Parse("2006-01-02", toStr); err == nil {
			end := t.Add(24*time.Hour - time.Nanosecond)
			f.To = &end
		}
	}
	apps, err := s.repo.ListApplications(r.Context(), f)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, apps)
}

func (s *Server) handleApplicationByID(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) < 2 {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	id, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid application id")
		return
	}

	if len(parts) == 2 && r.Method == http.MethodGet {
		detail, err := s.repo.GetApplicationDetail(r.Context(), id)
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "application not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		detail.AnswerPack = s.qaEng.BuildManualAnswerPack(r.Context(), detail.Application.CandidateID, detail.Posting)
		writeJSON(w, http.StatusOK, detail)
		return
	}

	if len(parts) == 3 && r.Method == http.MethodPost {
		switch parts[2] {
		case "start":
			detail, err := s.orch.StartOrAdvance(r.Context(), id)
			if err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
			writeJSON(w, http.StatusOK, detail)
			return
		case "approve":
			detail, err := s.orch.ApproveAndSubmit(r.Context(), id)
			if err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
			writeJSON(w, http.StatusOK, detail)
			return
		case "cancel":
			if err := s.orch.Cancel(r.Context(), id); err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"cancelled": true, "id": id})
			return
		}
	}
	writeError(w, http.StatusNotFound, "unknown endpoint")
}

func (s *Server) handleTasks(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "GET required")
		return
	}
	onlyPending := r.URL.Query().Get("pending") == "true"
	tasks, err := s.repo.ListManualTasks(r.Context(), onlyPending)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, tasks)
}

func (s *Server) handleTaskResolve(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) != 3 || parts[2] != "resolve" || r.Method != http.MethodPost {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	taskID, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid task id")
		return
	}
	var body struct {
		QuestionNorm     string `json:"question_norm"`
		Answer           string `json:"answer"`
		SaveApproved     bool   `json:"save_approved"`
		Scope            string `json:"scope"`
		MarkApplied      bool   `json:"mark_applied"`
		ConfirmationNote string `json:"confirmation_note"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json body")
		return
	}
	resRaw, _ := json.Marshal(body)
	task, err := s.repo.ResolveManualTask(r.Context(), taskID, resRaw)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}

	app, err := s.repo.GetApplication(r.Context(), task.ApplicationID)
	if err == nil {
		if body.SaveApproved && strings.TrimSpace(body.Answer) != "" {
			qKey := body.QuestionNorm
			if qKey == "" {
				qKey = qa.NormalizeQuestion(task.Prompt)
			}
			scope := body.Scope
			if scope == "" {
				scope = "global"
			}
			_, _ = s.repo.UpsertApprovedAnswer(r.Context(), store.ApprovedAnswer{
				CandidateID:  app.CandidateID,
				QuestionNorm: qKey,
				Answer:       body.Answer,
				Scope:        scope,
			})
		}

		// When the user completes a manual application (e.g. LinkedIn/Indeed/Naukri) and confirms receipt:
		if body.MarkApplied {
			_, _ = s.repo.AddEvidence(r.Context(), store.Evidence{
				ApplicationID: app.ID,
				Kind:          "portal_listing",
				Strength:      "strong",
				ArtifactPath:  "user_confirmed_manual_submission: " + body.ConfirmationNote,
			})
			now := time.Now().UTC()
			app.Status = store.StatusApplied
			app.AppliedAt = &now
			_ = s.repo.UpdateApplication(r.Context(), app)
			_ = s.repo.AppendEvent(r.Context(), app.ID, "manual_application_verified_by_user", body)
		} else {
			_ = s.repo.AppendEvent(r.Context(), app.ID, "manual_task_resolved", body)
		}
	}

	writeJSON(w, http.StatusOK, task)
}

func (s *Server) handleConfig(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]any{
			"config":      s.cfg,
			"null_fields": s.cfg.NullFields(),
		})
	case http.MethodPut:
		var incoming config.AppConfig
		if err := json.NewDecoder(r.Body).Decode(&incoming); err != nil {
			writeError(w, http.StatusBadRequest, "invalid config JSON: "+err.Error())
			return
		}
		s.cfg.Profile = incoming.Profile
		s.cfg.Rules = incoming.Rules
		s.cfg.NormalizeAndValidate()
		if err := s.cfg.Save(); err != nil {
			writeError(w, http.StatusInternalServerError, "save config failed: "+err.Error())
			return
		}
		s.pol.UpdateConfig(s.cfg)
		_, _ = s.profSvc.SyncFromConfig(r.Context(), s.cfg)
		writeJSON(w, http.StatusOK, map[string]any{
			"saved":       true,
			"config":      s.cfg,
			"null_fields": s.cfg.NullFields(),
		})
	default:
		writeError(w, http.StatusMethodNotAllowed, "GET or PUT required")
	}
}

func (s *Server) handleExport(w http.ResponseWriter, r *http.Request) {
	apps, err := s.repo.ListApplications(r.Context(), store.ApplicationFilter{})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	if format == "xlsx" {
		b, err := export.ToXLSX(apps)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
		w.Header().Set("Content-Disposition", `attachment; filename="jobber-applications.xlsx"`)
		_, _ = w.Write(b)
		return
	}
	b, err := export.ToCSV(apps)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="jobber-applications.csv"`)
	_, _ = w.Write(b)
}

func (s *Server) handlePause(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	s.pol.Pause()
	writeJSON(w, http.StatusOK, map[string]any{"paused": true})
}

func (s *Server) handleResume(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	s.pol.Resume()
	writeJSON(w, http.StatusOK, map[string]any{"paused": false})
}

func (s *Server) handleRunDiscovery(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	cand, err := s.repo.GetPrimaryCandidate(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	summary, err := s.discSvc.RunWatchlistSync(r.Context(), s.cfg, cand.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, summary)
}

func (s *Server) handleIngestAlert(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	var req struct {
		Sender  string `json:"sender"`
		Subject string `json:"subject"`
		Body    string `json:"body"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	cand, err := s.repo.GetPrimaryCandidate(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	items := discovery.ParseJobAlertEmail(req.Sender, req.Subject, req.Body)
	ingested := 0
	for _, dj := range items {
		if _, _, err := s.discSvc.IngestDiscoveredJob(r.Context(), s.cfg, cand.ID, dj); err == nil {
			ingested++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ingested": ingested})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
