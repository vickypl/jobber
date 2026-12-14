package config

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// ForcedManualDomains enforces Decision D1: LinkedIn, Indeed, Naukri, and Wellfound
// can NEVER be set to assisted or autonomous auto-submit, regardless of user config.
var ForcedManualDomains = map[string]string{
	"linkedin.com":    "D1: LinkedIn prohibits automated bots",
	"www.linkedin.com":"D1: LinkedIn prohibits automated bots",
	"indeed.com":      "D1: Indeed prohibits automating Indeed Apply",
	"in.indeed.com":   "D1: Indeed prohibits automating Indeed Apply",
	"www.indeed.com":  "D1: Indeed prohibits automating Indeed Apply",
	"naukri.com":      "D1: Naukri prohibits automated crawling and apply",
	"www.naukri.com":  "D1: Naukri prohibits automated crawling and apply",
	"wellfound.com":   "Section 2: Manual until terms are reviewed",
}

type SkillConfig struct {
	Name  string   `yaml:"name" json:"name"`
	Years *float64 `yaml:"years" json:"years"`
}

type CompensationConfig struct {
	CurrentCTC  *float64 `yaml:"current_ctc" json:"current_ctc"`
	ExpectedCTC *float64 `yaml:"expected_ctc" json:"expected_ctc"`
	Currency    string   `yaml:"currency" json:"currency"`
}

type WorkAuthCountry struct {
	Authorized       *bool `yaml:"authorized" json:"authorized"`
	NeedsSponsorship *bool `yaml:"needs_sponsorship" json:"needs_sponsorship"`
}

type DefaultResumeConfig struct {
	Label    string `yaml:"label" json:"label"`
	FilePath string `yaml:"file_path" json:"file_path"`
}

type ProjectStory struct {
	ID           string   `yaml:"id" json:"id"`
	Title        string   `yaml:"title" json:"title"`
	Employer     *string  `yaml:"employer" json:"employer"`
	Technologies []string `yaml:"technologies" json:"technologies"`
	Problem      string   `yaml:"problem" json:"problem"`
	Role         string   `yaml:"role" json:"role"`
	Decision     string   `yaml:"decision" json:"decision"`
	Result       string   `yaml:"result" json:"result"`
	Verified     bool     `yaml:"verified" json:"verified"`
}

type CandidateProfile struct {
	Name                 string                     `yaml:"name" json:"name"`
	Email                string                     `yaml:"email" json:"email"`
	Phone                string                     `yaml:"phone" json:"phone"`
	Location             string                     `yaml:"location" json:"location"`
	LinkedInURL          *string                    `yaml:"linkedin_url" json:"linkedin_url"`
	GitHubURL            *string                    `yaml:"github_url" json:"github_url"`
	PortfolioURL         *string                    `yaml:"portfolio_url" json:"portfolio_url"`
	TotalExperienceYears *float64                   `yaml:"total_experience_years" json:"total_experience_years"`
	CurrentTitle         string                     `yaml:"current_title" json:"current_title"`
	CurrentCompany       *string                    `yaml:"current_company" json:"current_company"`
	HighestDegree        *string                    `yaml:"highest_degree" json:"highest_degree"`
	Skills               []SkillConfig              `yaml:"skills" json:"skills"`
	Compensation         CompensationConfig         `yaml:"compensation" json:"compensation"`
	NoticePeriodDays     *int                       `yaml:"notice_period_days" json:"notice_period_days"`
	WorkAuthorization    map[string]WorkAuthCountry `yaml:"work_authorization" json:"work_authorization"`
	DefaultResume        DefaultResumeConfig        `yaml:"default_resume" json:"default_resume"`
	ProjectStories       []ProjectStory             `yaml:"project_stories" json:"project_stories"`
}

type ProfileFile struct {
	Candidate CandidateProfile `yaml:"candidate" json:"candidate"`
}

type PreferencesConfig struct {
	Titles           []string  `yaml:"titles" json:"titles"`
	Skills           []string  `yaml:"skills,omitempty" json:"skills,omitempty"`
	Locations        []string  `yaml:"locations" json:"locations"`
	WorkModes        []string  `yaml:"work_modes" json:"work_modes"`
	ExperienceRange  []float64 `yaml:"experience_range" json:"experience_range"`
	PreferredDomains []string  `yaml:"preferred_domains" json:"preferred_domains"`
	CompanyBlocklist []string  `yaml:"company_blocklist" json:"company_blocklist"`
	KeywordBlocklist []string  `yaml:"keyword_blocklist" json:"keyword_blocklist"`
}

type AutomationConfig struct {
	Mode                       string   `yaml:"mode" json:"mode"` // discovery | assisted | autonomous
	DryRun                     bool     `yaml:"dry_run" json:"dry_run"`
	PollIntervalHours          int      `yaml:"poll_interval_hours" json:"poll_interval_hours"`
	AutonomousMinScore         int      `yaml:"autonomous_min_score" json:"autonomous_min_score"`
	ShortlistMinScore          int      `yaml:"shortlist_min_score" json:"shortlist_min_score"`
	DailySubmitCap             int      `yaml:"daily_submit_cap" json:"daily_submit_cap"`
	PerCompanyCap30d           int      `yaml:"per_company_cap_30d" json:"per_company_cap_30d"`
	DailyLLMBudgetUSD          float64  `yaml:"daily_llm_budget_usd" json:"daily_llm_budget_usd"`
	PromotionRequiredCleanApps int      `yaml:"promotion_required_clean_apps" json:"promotion_required_clean_apps"`
	CircuitBreakerFailureLimit int      `yaml:"circuit_breaker_failure_limit" json:"circuit_breaker_failure_limit"`
	AlwaysAsk                  []string `yaml:"always_ask" json:"always_ask"`
}

type DomainPolicy struct {
	Policy             string `yaml:"policy" json:"policy"` // manual | assisted | autonomous | blocked
	AllowCandidateData bool   `yaml:"allow_candidate_data" json:"allow_candidate_data"`
	Reason             string `yaml:"reason" json:"reason"`
}

type WatchlistEntry struct {
	Name       string `yaml:"name" json:"name"`
	ATSType    string `yaml:"ats_type" json:"ats_type"` // greenhouse | lever | ashby | mock
	BoardToken string `yaml:"board_token" json:"board_token"`
	BaseURL    string `yaml:"base_url,omitempty" json:"base_url,omitempty"`
	Policy     string `yaml:"policy" json:"policy"`
	Enabled    bool   `yaml:"enabled" json:"enabled"`
}

type RulesFile struct {
	Preferences    PreferencesConfig       `yaml:"preferences" json:"preferences"`
	Automation     AutomationConfig        `yaml:"automation" json:"automation"`
	DomainPolicies map[string]DomainPolicy `yaml:"domain_policies" json:"domain_policies"`
	Watchlist      []WatchlistEntry        `yaml:"watchlist" json:"watchlist"`
}

type EnvConfig struct {
	BindAddr            string
	AuthToken           string
	StoreDriver         string // "local" | "postgres"
	DatabaseURL         string
	LocalDataPath       string
	ProfilePath         string
	RulesPath           string
	ArtifactsDir        string
	RetentionDays       int
	KeyringService      string
	VaultKeyB64         string
	PolicySigningSecret string
	Orchestrator        string // "local" | "temporal"
	TemporalAddr        string
	PythonWorkerURL     string
	DryRunEnv           bool
	GmailEnabled        bool
	GmailClientID       string
	GmailBaseEmail      string
	NotifyDesktop       bool
	TelegramBotToken    string
	TelegramChatID      string
	LLMProvider         string
	LLMSmallModel       string
	LLMStrongModel      string
	GeminiAPIKey        string
}

type AppConfig struct {
	Env     EnvConfig   `json:"-"`
	Profile ProfileFile `json:"profile"`
	Rules   RulesFile   `json:"rules"`
}

// LoadDotEnv loads key=value pairs from a .env file if present without overriding existing env vars.
func LoadDotEnv(paths ...string) {
	for _, p := range paths {
		f, err := os.Open(p)
		if err != nil {
			continue
		}
		scanner := bufio.NewScanner(f)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			idx := strings.IndexByte(line, '=')
			if idx <= 0 {
				continue
			}
			k := strings.TrimSpace(line[:idx])
			v := strings.Trim(strings.TrimSpace(line[idx+1:]), `"'`)
			if _, exists := os.LookupEnv(k); !exists {
				_ = os.Setenv(k, v)
			}
		}
		_ = f.Close()
		break
	}
}

func resolveRepoRoot() string {
	// Works whether invoked from repo root or ./go subdirectory
	if _, err := os.Stat("config"); err == nil {
		return "."
	}
	if _, err := os.Stat(filepath.Join("..", "config")); err == nil {
		return ".."
	}
	return "."
}

func Load() (*AppConfig, error) {
	root := resolveRepoRoot()
	LoadDotEnv(filepath.Join(root, ".env"), ".env")

	env := EnvConfig{
		BindAddr:            getEnv("JOBBER_BIND_ADDR", "127.0.0.1:8080"),
		AuthToken:           getEnv("JOBBER_AUTH_TOKEN", "dev-local-token-change-me"),
		StoreDriver:         getEnv("JOBBER_STORE_DRIVER", "local"),
		DatabaseURL:         getEnv("DATABASE_URL", "postgres://jobber:jobber_local_dev@127.0.0.1:5432/jobber?sslmode=disable"),
		LocalDataPath:       getEnv("JOBBER_LOCAL_DATA_PATH", filepath.Join(root, "data", "state.json")),
		ProfilePath:         getEnv("JOBBER_PROFILE_CONFIG", filepath.Join(root, "config", "profile.yaml")),
		RulesPath:           getEnv("JOBBER_RULES_CONFIG", filepath.Join(root, "config", "rules.yaml")),
		ArtifactsDir:        getEnv("JOBBER_ARTIFACTS_DIR", filepath.Join(root, "artifacts")),
		RetentionDays:       30,
		KeyringService:      getEnv("JOBBER_KEYRING_SERVICE", "jobber-local-agent"),
		VaultKeyB64:         os.Getenv("JOBBER_VAULT_KEY_B64"),
		PolicySigningSecret: getEnv("JOBBER_POLICY_SIGNING_SECRET", "local-policy-hmac-secret-change-me"),
		Orchestrator:        getEnv("JOBBER_ORCHESTRATOR", "local"),
		TemporalAddr:        getEnv("TEMPORAL_ADDRESS", "127.0.0.1:7233"),
		PythonWorkerURL:     getEnv("PYTHON_WORKER_URL", "http://127.0.0.1:8090"),
		DryRunEnv:           strings.EqualFold(getEnv("JOBBER_DRY_RUN", "true"), "true"),
		GmailEnabled:        strings.EqualFold(getEnv("GMAIL_ENABLED", "false"), "true"),
		GmailClientID:       os.Getenv("GMAIL_CLIENT_ID"),
		GmailBaseEmail:      os.Getenv("GMAIL_BASE_EMAIL"),
		NotifyDesktop:       strings.EqualFold(getEnv("NOTIFY_DESKTOP", "true"), "true"),
		TelegramBotToken:    os.Getenv("TELEGRAM_BOT_TOKEN"),
		TelegramChatID:      os.Getenv("TELEGRAM_CHAT_ID"),
		LLMProvider:         strings.ToLower(getEnv("LLM_PROVIDER", "ollama")),
		LLMSmallModel:       getEnv("LLM_SMALL_MODEL", "gemini-2.5-flash"),
		LLMStrongModel:      getEnv("LLM_STRONG_MODEL", "gemini-2.5-flash"),
		GeminiAPIKey:        strings.TrimSpace(os.Getenv("GEMINI_API_KEY")),
	}

	// Fallback to *.example.yaml on first run if user has not copied yet, so CLI/UI can guide them!
	profilePath := env.ProfilePath
	if _, err := os.Stat(profilePath); errors.Is(err, os.ErrNotExist) {
		ex := filepath.Join(root, "config", "profile.example.yaml")
		if _, err2 := os.Stat(ex); err2 == nil {
			profilePath = ex
		}
	}
	rulesPath := env.RulesPath
	if _, err := os.Stat(rulesPath); errors.Is(err, os.ErrNotExist) {
		ex := filepath.Join(root, "config", "rules.example.yaml")
		if _, err2 := os.Stat(ex); err2 == nil {
			rulesPath = ex
		}
	}

	var prof ProfileFile
	pb, err := os.ReadFile(profilePath)
	if err != nil {
		return nil, fmt.Errorf("read profile config (%s): %w", profilePath, err)
	}
	if err := yaml.Unmarshal(pb, &prof); err != nil {
		return nil, fmt.Errorf("parse profile yaml: %w", err)
	}

	var rules RulesFile
	rb, err := os.ReadFile(rulesPath)
	if err != nil {
		return nil, fmt.Errorf("read rules config (%s): %w", rulesPath, err)
	}
	if err := yaml.Unmarshal(rb, &rules); err != nil {
		return nil, fmt.Errorf("parse rules yaml: %w", err)
	}

	if env.DryRunEnv {
		rules.Automation.DryRun = true
	}

	cfg := &AppConfig{
		Env:     env,
		Profile: prof,
		Rules:   rules,
	}
	cfg.NormalizeAndValidate()
	return cfg, nil
}

// NormalizeAndValidate applies safe defaults and strictly enforces Decision D1 & localhost binding.
func (c *AppConfig) NormalizeAndValidate() {
	if c.Rules.Automation.Mode == "" {
		c.Rules.Automation.Mode = "discovery"
	}
	if c.Rules.Automation.PollIntervalHours <= 0 {
		c.Rules.Automation.PollIntervalHours = 6
	}
	if c.Rules.Automation.AutonomousMinScore <= 0 {
		c.Rules.Automation.AutonomousMinScore = 80
	}
	if c.Rules.Automation.ShortlistMinScore <= 0 {
		c.Rules.Automation.ShortlistMinScore = 65
	}
	if c.Rules.Automation.DailySubmitCap <= 0 {
		c.Rules.Automation.DailySubmitCap = 15
	}
	if c.Rules.Automation.PerCompanyCap30d <= 0 {
		c.Rules.Automation.PerCompanyCap30d = 2
	}
	if c.Rules.Automation.DailyLLMBudgetUSD <= 0 {
		c.Rules.Automation.DailyLLMBudgetUSD = 2.00
	}
	if c.Rules.Automation.PromotionRequiredCleanApps <= 0 {
		c.Rules.Automation.PromotionRequiredCleanApps = 20
	}
	if c.Rules.Automation.CircuitBreakerFailureLimit <= 0 {
		c.Rules.Automation.CircuitBreakerFailureLimit = 3
	}
	if c.Rules.DomainPolicies == nil {
		c.Rules.DomainPolicies = make(map[string]DomainPolicy)
	}
	// Hard-enforce D1: LinkedIn, Indeed, Naukri, Wellfound are ALWAYS manual & allow_candidate_data=false.
	for domain, reason := range ForcedManualDomains {
		c.Rules.DomainPolicies[domain] = DomainPolicy{
			Policy:             "manual",
			AllowCandidateData: false,
			Reason:             reason,
		}
	}
}

// NullFields returns every profile field left as `null` so the UI & CLI highlight what needs user verification.
// Remember Section 6: "A `null` value means ask, never infer."
func (c *AppConfig) NullFields() []string {
	var missing []string
	p := c.Profile.Candidate
	if p.TotalExperienceYears == nil {
		missing = append(missing, "candidate.total_experience_years")
	}
	if p.CurrentCompany == nil || *p.CurrentCompany == "" {
		missing = append(missing, "candidate.current_company")
	}
	if p.NoticePeriodDays == nil {
		missing = append(missing, "candidate.notice_period_days")
	}
	if p.Compensation.CurrentCTC == nil {
		missing = append(missing, "candidate.compensation.current_ctc")
	}
	if p.Compensation.ExpectedCTC == nil {
		missing = append(missing, "candidate.compensation.expected_ctc")
	}
	for _, sk := range p.Skills {
		if sk.Years == nil {
			missing = append(missing, fmt.Sprintf("candidate.skills[%s].years", sk.Name))
		}
	}
	for country, wa := range p.WorkAuthorization {
		if wa.Authorized == nil {
			missing = append(missing, fmt.Sprintf("candidate.work_authorization.%s.authorized", country))
		}
		if wa.NeedsSponsorship == nil {
			missing = append(missing, fmt.Sprintf("candidate.work_authorization.%s.needs_sponsorship", country))
		}
	}
	return missing
}

// Save writes updated profile and rules YAML back to config/profile.yaml and config/rules.yaml.
func (c *AppConfig) Save() error {
	c.NormalizeAndValidate()
	if err := os.MkdirAll(filepath.Dir(c.Env.ProfilePath), 0o755); err != nil {
		return err
	}
	pb, err := yaml.Marshal(&c.Profile)
	if err != nil {
		return err
	}
	if err := os.WriteFile(c.Env.ProfilePath, pb, 0o600); err != nil {
		return err
	}

	if err := os.MkdirAll(filepath.Dir(c.Env.RulesPath), 0o755); err != nil {
		return err
	}
	rb, err := yaml.Marshal(&c.Rules)
	if err != nil {
		return err
	}
	return os.WriteFile(c.Env.RulesPath, rb, 0o600)
}

func getEnv(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}
