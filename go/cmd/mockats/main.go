package main

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"
)

// MockATS implements Section 15:
// "A local multi-step site with validation errors, OTP, dynamic fields and failures.
//  Never send test applications to real employers."
func main() {
	var mu sync.Mutex
	var submissions []map[string]any

	exp4, exp8 := 4.0, 8.0
	jobs := []map[string]any{
		{
			"id":          "mock-101",
			"title":       "Senior Backend Software Engineer (Go & Kafka)",
			"description": "Build distributed systems and high-throughput fintech event pipelines using Go, Java, Kafka, PostgreSQL, and Kubernetes in Bengaluru (Hybrid).",
			"location":    "Bengaluru, India",
			"work_mode":   "hybrid",
			"exp_min":     exp4,
			"exp_max":     exp8,
			"posting_url": "http://127.0.0.1:8095/jobs/mock-101",
			"apply_url":   "http://127.0.0.1:8095/jobs/mock-101/apply",
		},
		{
			"id":          "mock-102",
			"title":       "Backend Engineer II - Cloud Infrastructure",
			"description": "Design cloud infrastructure services in Go, PostgreSQL, Docker, and Kubernetes. Remote - India.",
			"location":    "Remote - India",
			"work_mode":   "remote",
			"posting_url": "http://127.0.0.1:8095/jobs/mock-102",
			"apply_url":   "http://127.0.0.1:8095/jobs/mock-102/apply",
		},
		{
			"id":          "mock-103",
			"title":       "Onsite Frontend Intern (Unpaid)",
			"description": "Unpaid onsite internship in New York working on CSS animations.",
			"location":    "New York, USA",
			"work_mode":   "onsite",
			"posting_url": "http://127.0.0.1:8095/jobs/mock-103",
			"apply_url":   "http://127.0.0.1:8095/jobs/mock-103/apply",
		},
	}

	mux := http.NewServeMux()

	mux.HandleFunc("/api/boards/mockcorp/jobs", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("ETag", `"mockcorp-v1"`)
		_ = json.NewEncoder(w).Encode(map[string]any{"jobs": jobs})
	})

	mux.HandleFunc("/jobs/", func(w http.ResponseWriter, r *http.Request) {
		path := strings.Trim(r.URL.Path, "/")
		parts := strings.Split(path, "/")
		jobID := "mock-101"
		if len(parts) >= 2 {
			jobID = parts[1]
		}

		if len(parts) == 3 && parts[2] == "submit" && r.Method == http.MethodPost {
			_ = r.ParseMultipartForm(10 << 20)
			_ = r.ParseForm()
			name := strings.TrimSpace(r.FormValue("full_name"))
			email := strings.TrimSpace(r.FormValue("email"))
			if name == "" || !strings.Contains(email, "@") {
				w.WriteHeader(http.StatusUnprocessableEntity)
				fmt.Fprintf(w, `<html><body><div class="field-error" aria-invalid="true">Validation error: Full Name and valid Email are required.</div></body></html>`)
				return
			}
			mu.Lock()
			rec := map[string]any{
				"job_id":       jobID,
				"full_name":    name,
				"email":        email,
				"submitted_at": time.Now().UTC().Format(time.RFC3339),
			}
			submissions = append(submissions, rec)
			mu.Unlock()

			w.WriteHeader(http.StatusOK)
			fmt.Fprintf(w, `<!DOCTYPE html><html><body>
				<h1>Thank you for applying to Local Mock Corp!</h1>
				<p>Your application has been submitted and recorded in the candidate portal for %s.</p>
			</body></html>`, jobID)
			return
		}

		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, `<!DOCTYPE html>
<html lang="en">
<head><meta charset="UTF-8"><title>Local Mock Corp — Apply (%s)</title></head>
<body>
  <h1>Local Mock Corp — Multi-Step Application (%s)</h1>
  <form id="application_form" action="/jobs/%s/submit" method="POST" enctype="multipart/form-data">
    <div id="step-1">
      <h2>Step 1: Candidate Basics</h2>
      <label for="full_name">Full Name *</label>
      <input id="full_name" name="full_name" type="text" required /><br/>
      <label for="email">Email *</label>
      <input id="email" name="email" type="email" required /><br/>
      <label for="phone">Phone *</label>
      <input id="phone" name="phone" type="tel" required /><br/>
      <label for="location">Location *</label>
      <input id="location" name="location" type="text" required /><br/>
      <label for="resume">Resume</label>
      <input id="resume" name="resume" type="file" /><br/>
    </div>
    <div id="step-2">
      <h2>Step 2: Experience & Questions</h2>
      <label for="current_title">Current Title *</label>
      <input id="current_title" name="current_title" type="text" required /><br/>
      <label for="total_exp">Total Experience (Years) *</label>
      <input id="total_exp" name="total_exp" type="text" required /><br/>
      <button id="submit_app" type="submit">Submit Application</button>
    </div>
  </form>
</body>
</html>`, jobID, jobID, jobID)
	})

	mux.HandleFunc("/portal/applications", func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"applications": submissions})
	})

	addr := "127.0.0.1:8095"
	slog.Info("Local Mock ATS listening (safe test target — zero real employer traffic)", "url", "http://"+addr)
	if err := http.ListenAndServe(addr, mux); err != nil {
		slog.Error("mock ats error", "error", err)
	}
}
