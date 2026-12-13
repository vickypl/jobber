package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"jobber/internal/config"
	"jobber/internal/discovery"
	"jobber/internal/export"
	"jobber/internal/mail"
	"jobber/internal/notify"
	"jobber/internal/policy"
	"jobber/internal/profile"
	"jobber/internal/qa"
	"jobber/internal/store"
	"jobber/internal/vault"
	"jobber/internal/workflow"
)

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(0)
	}
	cmd := os.Args[1]
	args := os.Args[2:]

	if cmd == "init" {
		if err := runInit(); err != nil {
			fatal(err)
		}
		return
	}
	if cmd == "help" || cmd == "--help" || cmd == "-h" {
		printUsage()
		return
	}

	cfg, err := config.Load()
	if err != nil {
		fatal(err)
	}
	repo, err := store.Open(cfg)
	if err != nil {
		fatal(err)
	}
	defer repo.Close()

	ctx := context.Background()
	profSvc := profile.NewService(repo)
	cand, err := profSvc.SyncFromConfig(ctx, cfg)
	if err != nil {
		fatal(err)
	}

	pol := policy.NewEngine(cfg, repo)
	qaEng := qa.NewEngine(repo, pol)
	discSvc := discovery.NewService(repo)
	notif := notify.New(cfg)
	orch := workflow.NewOrchestrator(cfg, repo, pol, qaEng, notif)

	switch cmd {
	case "doctor", "check-config":
		runDoctor(cfg, cand)

	case "import-resume":
		fs := flag.NewFlagSet("import-resume", flag.ExitOnError)
		file := fs.String("file", "", "Path to PDF or DOCX resume")
		label := fs.String("label", "Primary", "Label for this resume version")
		_ = fs.Parse(args)
		if *file == "" {
			fatal(fmt.Errorf("--file is required"))
		}
		res, err := profSvc.ImportResume(ctx, cand.ID, *label, *file, nil)
		if err != nil {
			fatal(err)
		}
		fmt.Printf("Imported resume #%d (%s) SHA-256: %s\n", res.ID, res.Label, res.SHA256)

	case "discover":
		sum, err := discSvc.RunWatchlistSync(ctx, cfg, cand.ID)
		if err != nil {
			fatal(err)
		}
		b, _ := json.MarshalIndent(sum, "", "  ")
		fmt.Println(string(b))

	case "ingest-alert":
		fs := flag.NewFlagSet("ingest-alert", flag.ExitOnError)
		from := fs.String("from", "jobs-listings@linkedin.com", "Alert sender email")
		subj := fs.String("subject", "Job Alert", "Alert email subject")
		body := fs.String("body", "", "Alert line: Title | Company | Location | https://...")
		_ = fs.Parse(args)
		if *body == "" {
			fatal(fmt.Errorf("--body is required (e.g. \"Backend Engineer (Go) | Acme | Bengaluru | https://www.linkedin.com/jobs/view/123\")"))
		}
		items := discovery.ParseJobAlertEmail(*from, *subj, *body)
		for _, dj := range items {
			shortlisted, _, err := discSvc.IngestDiscoveredJob(ctx, cfg, cand.ID, dj)
			if err != nil {
				fatal(err)
			}
			fmt.Printf("Ingested '%s' at %s (source=%s, shortlisted=%v)\n", dj.Title, dj.CompanyName, dj.Source, shortlisted)
		}

	case "jobs":
		fs := flag.NewFlagSet("jobs", flag.ExitOnError)
		minScore := fs.Int("min-score", 0, "Minimum match score (0-100)")
		_ = fs.Parse(args)
		jobs, err := repo.ListScoredJobs(ctx, cand.ID, store.JobFilter{MinScore: *minScore})
		if err != nil {
			fatal(err)
		}
		if len(jobs) == 0 {
			fmt.Println("No jobs found. Run `jobber discover` or `jobber ingest-alert` first.")
			return
		}
		for _, j := range jobs {
			sc := 0
			exp := ""
			if j.Match != nil {
				sc = j.Match.Score
				exp = j.Match.Explanation
			}
			fmt.Printf("[Posting #%d] Score %d/100 | %s @ %s (%s) [%s]\n  URL: %s\n  %s\n\n",
				j.Posting.ID, sc, j.Posting.Title, j.Posting.CompanyName, j.Posting.Location, j.ApplicationStatus, j.Posting.PostingURL, exp)
		}

	case "apply":
		if len(args) < 1 {
			fatal(fmt.Errorf("usage: jobber apply <job_posting_id>"))
		}
		pid, err := strconv.ParseInt(args[0], 10, 64)
		if err != nil {
			fatal(err)
		}
		jp, err := repo.GetJobPosting(ctx, pid)
		if err != nil {
			fatal(err)
		}
		app, _ := repo.GetApplicationByGroup(ctx, cand.ID, jp.JobGroupID)
		if app == nil {
			created, err := repo.CreateApplication(ctx, store.Application{
				CandidateID:  cand.ID,
				JobGroupID:   jp.JobGroupID,
				JobPostingID: jp.ID,
				Status:       store.StatusShortlisted,
				ATSType:      strings.Split(jp.Source, ":")[0],
			})
			if err != nil {
				fatal(err)
			}
			app = &created
		}
		detail, err := orch.StartOrAdvance(ctx, app.ID)
		if err != nil {
			fatal(err)
		}
		b, _ := json.MarshalIndent(detail, "", "  ")
		fmt.Println(string(b))

	case "tasks":
		tasks, err := repo.ListManualTasks(ctx, true)
		if err != nil {
			fatal(err)
		}
		if len(tasks) == 0 {
			fmt.Println("No pending Manual Queue tasks.")
			return
		}
		for _, t := range tasks {
			fmt.Printf("[Task #%d | App #%d] %s — %s (%s)\n  Prompt: %s\n  Link:   %s\n\n",
				t.ID, t.ApplicationID, t.CompanyName, t.JobTitle, t.Reason, t.Prompt, t.ApplyURL)
		}

	case "resolve":
		fs := flag.NewFlagSet("resolve", flag.ExitOnError)
		ans := fs.String("answer", "", "Your answer or confirmation note")
		save := fs.Bool("save-approved", false, "Save as reusable approved answer")
		scope := fs.String("scope", "global", "Scope (global or company:<slug>)")
		applied := fs.Bool("mark-applied", false, "Mark manual application as verified applied")
		if len(args) < 1 {
			fatal(fmt.Errorf("usage: jobber resolve <task_id> --answer \"...\" [--save-approved] [--mark-applied]"))
		}
		tid, err := strconv.ParseInt(args[0], 10, 64)
		if err != nil {
			fatal(err)
		}
		_ = fs.Parse(args[1:])
		resBytes, _ := json.Marshal(map[string]any{
			"answer":        *ans,
			"save_approved": *save,
			"mark_applied":  *applied,
		})
		task, err := repo.ResolveManualTask(ctx, tid, resBytes)
		if err != nil {
			fatal(err)
		}
		if *save && *ans != "" {
			_, _ = repo.UpsertApprovedAnswer(ctx, store.ApprovedAnswer{
				CandidateID:  cand.ID,
				QuestionNorm: qa.NormalizeQuestion(task.Prompt),
				Answer:       *ans,
				Scope:        *scope,
			})
		}
		if *applied {
			app, err := repo.GetApplication(ctx, task.ApplicationID)
			if err == nil {
				_, _ = repo.AddEvidence(ctx, store.Evidence{
					ApplicationID: app.ID,
					Kind:          "portal_listing",
					Strength:      "strong",
					ArtifactPath:  "cli_manual_confirmation: " + *ans,
				})
				now := time.Now().UTC()
				app.Status = store.StatusApplied
				app.AppliedAt = &now
				_ = repo.UpdateApplication(ctx, app)
			}
		}
		fmt.Printf("Resolved Manual Queue task #%d.\n", task.ID)

	case "gmail-auth":
		pkce, err := mail.NewDesktopPKCE(cfg.Env.GmailClientID, 8765)
		if err != nil {
			fatal(fmt.Errorf("%w (set GMAIL_CLIENT_ID in .env first)", err))
		}
		fmt.Println("Open this OAuth 2.0 PKCE URL (scope: gmail.readonly ONLY):")
		fmt.Println(pkce.AuthURL)

	case "export":
		fs := flag.NewFlagSet("export", flag.ExitOnError)
		format := fs.String("format", "csv", "csv or xlsx")
		outPath := fs.String("out", "", "Output file path")
		_ = fs.Parse(args)
		apps, err := repo.ListApplications(ctx, store.ApplicationFilter{})
		if err != nil {
			fatal(err)
		}
		var data []byte
		if strings.EqualFold(*format, "xlsx") {
			data, err = export.ToXLSX(apps)
			if *outPath == "" {
				*outPath = "jobber-applications.xlsx"
			}
		} else {
			data, err = export.ToCSV(apps)
			if *outPath == "" {
				*outPath = "jobber-applications.csv"
			}
		}
		if err != nil {
			fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(*outPath), 0o755); err != nil {
			fatal(err)
		}
		if err := os.WriteFile(*outPath, data, 0o600); err != nil {
			fatal(err)
		}
		fmt.Printf("Exported %d applications to %s\n", len(apps), *outPath)

	case "wipe":
		// Section 13: "Provide a one-command export and wipe."
		fs := flag.NewFlagSet("wipe", flag.ExitOnError)
		exportFirst := fs.Bool("export-first", true, "Export CSV backup before wiping")
		_ = fs.Parse(args)
		if *exportFirst {
			apps, _ := repo.ListApplications(ctx, store.ApplicationFilter{})
			if b, err := export.ToCSV(apps); err == nil {
				backup := fmt.Sprintf("jobber-backup-before-wipe-%d.csv", time.Now().Unix())
				_ = os.WriteFile(backup, b, 0o600)
				fmt.Printf("Saved CSV backup to %s\n", backup)
			}
		}
		if err := repo.WipeAll(ctx); err != nil {
			fatal(err)
		}
		_ = os.RemoveAll(cfg.Env.ArtifactsDir)
		fmt.Println("All database records and sensitive artifacts wiped.")

	default:
		printUsage()
		os.Exit(1)
	}
}

func runInit() error {
	root := "."
	if _, err := os.Stat("config"); err != nil {
		if _, err2 := os.Stat(filepath.Join("..", "config")); err2 == nil {
			root = ".."
		}
	}
	copyIfMissing := func(src, dst string) error {
		if _, err := os.Stat(dst); err == nil {
			fmt.Printf("  [exists] %s\n", dst)
			return nil
		}
		b, err := os.ReadFile(src)
		if err != nil {
			return err
		}
		if err := os.WriteFile(dst, b, 0o600); err != nil {
			return err
		}
		fmt.Printf("  [created] %s\n", dst)
		return nil
	}

	if err := copyIfMissing(filepath.Join(root, "config", "profile.example.yaml"), filepath.Join(root, "config", "profile.yaml")); err != nil {
		return err
	}
	if err := copyIfMissing(filepath.Join(root, "config", "rules.example.yaml"), filepath.Join(root, "config", "rules.yaml")); err != nil {
		return err
	}

	envDst := filepath.Join(root, ".env")
	if _, err := os.Stat(envDst); err != nil {
		b, err := os.ReadFile(filepath.Join(root, ".env.example"))
		if err != nil {
			return err
		}
		authTok := randomHex(24)
		hmacSec := randomHex(24)
		vaultKey, _ := vault.GenerateKeyB64()

		content := string(b)
		content = strings.Replace(content, "change-me-generate-a-long-random-local-token", authTok, 1)
		content = strings.Replace(content, "change-me-policy-engine-hmac-secret", hmacSec, 1)
		content = strings.Replace(content, "JOBBER_VAULT_KEY_B64=", "JOBBER_VAULT_KEY_B64="+vaultKey, 1)
		if err := os.WriteFile(envDst, []byte(content), 0o600); err != nil {
			return err
		}
		fmt.Printf("  [created] %s (generated fresh JOBBER_AUTH_TOKEN, HMAC secret, and AES-256 Vault key)\n", envDst)
		fmt.Printf("\nYour Dashboard login token (JOBBER_AUTH_TOKEN) is:\n  %s\n", authTok)
	} else {
		fmt.Printf("  [exists] %s\n", envDst)
	}
	_ = os.MkdirAll(filepath.Join(root, "resumes"), 0o700)
	_ = os.MkdirAll(filepath.Join(root, "data"), 0o700)
	_ = os.MkdirAll(filepath.Join(root, "artifacts"), 0o700)
	fmt.Println("\nNext step: edit config/profile.yaml to fill every `null` field, then run `jobber doctor`.")
	return nil
}

func runDoctor(cfg *config.AppConfig, cand store.Candidate) {
	fmt.Println("=== Jobber First-Time Configuration Audit ===")
	fmt.Printf("Candidate:      %s (ID #%d)\n", cand.FullName, cand.ID)
	fmt.Printf("Bind Address:   http://%s\n", cfg.Env.BindAddr)
	fmt.Printf("Store Driver:   %s\n", cfg.Env.StoreDriver)
	fmt.Printf("Mode:           %s (dry_run=%v)\n", cfg.Rules.Automation.Mode, cfg.Rules.Automation.DryRun)
	fmt.Printf("Thresholds:     shortlist>=%d, autonomous>=%d, daily_cap=%d, llm_budget=$%.2f/day\n",
		cfg.Rules.Automation.ShortlistMinScore,
		cfg.Rules.Automation.AutonomousMinScore,
		cfg.Rules.Automation.DailySubmitCap,
		cfg.Rules.Automation.DailyLLMBudgetUSD,
	)
	missing := cfg.NullFields()
	if len(missing) == 0 {
		fmt.Println("\n[OK] Zero `null` fields remaining in config/profile.yaml!")
	} else {
		fmt.Printf("\n[ACTION NEEDED] %d profile fields are `null` (agent will ask you instead of guessing):\n", len(missing))
		for _, m := range missing {
			fmt.Printf("  - %s\n", m)
		}
	}
}

func randomHex(nBytes int) string {
	buf := make([]byte, nBytes)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}

func printUsage() {
	fmt.Println(`Jobber CLI — Local-First Job Search & Application Agent

Commands:
  init               Initialize .env, config/profile.yaml, config/rules.yaml & local secrets
  doctor             Audit your configuration and list any remaining null profile fields
  import-resume      Register a PDF/DOCX resume (--file path/to/resume.pdf --label Primary)
  discover           Poll enabled ATS watchlists, deduplicate, and score jobs
  ingest-alert       Score a LinkedIn/Indeed/Naukri job alert (--body "Title | Company | Location | URL")
  jobs               List discovered jobs sorted by score (--min-score 65)
  apply <posting_id> Prepare Manual Answer Pack or start Assisted browser workflow
  tasks              List pending Manual Queue tasks
  resolve <task_id>  Resolve a Manual Queue task (--answer "..." [--save-approved] [--mark-applied])
  gmail-auth         Print Desktop OAuth 2.0 PKCE URL (gmail.readonly scope only)
  export             Export tracked applications (--format csv|xlsx --out file)
  wipe               One-command CSV backup and complete wipe of local records & artifacts`)
}

func fatal(err error) {
	fmt.Fprintf(os.Stderr, "error: %v\n", err)
	os.Exit(1)
}
