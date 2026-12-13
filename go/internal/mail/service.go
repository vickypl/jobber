package mail

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"jobber/internal/dedup"
)

// GmailReadOnlyScope is the ONLY OAuth scope permitted (Section 10: "gmail.readonly only").
const GmailReadOnlyScope = "https://www.googleapis.com/auth/gmail.readonly"

var (
	otpPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)(?:verification|security|confirm(?:ation)?|login|one[-\s]?time)\s*(?:code|pin|passcode|otp)[^\d]{0,20}\b(\d{4,8})\b`),
		regexp.MustCompile(`(?i)\b(\d{6})\b[^\n]{0,30}(?:is your|verification code|expires in)`),
	}
	linkPattern = regexp.MustCompile(`https?://[^\s<>"')]+`)
)

// PKCEChallenge holds Desktop OAuth 2.0 PKCE parameters (Section 10).
type PKCEChallenge struct {
	Verifier    string
	Challenge   string
	State       string
	RedirectURI string
	AuthURL     string
}

// NewDesktopPKCE builds an OAuth 2.0 Desktop loopback authorization URL with S256 PKCE and gmail.readonly scope.
func NewDesktopPKCE(clientID string, loopbackPort int) (PKCEChallenge, error) {
	if strings.TrimSpace(clientID) == "" {
		return PKCEChallenge{}, errors.New("GMAIL_CLIENT_ID is empty")
	}
	vBytes := make([]byte, 32)
	sBytes := make([]byte, 16)
	if _, err := rand.Read(vBytes); err != nil {
		return PKCEChallenge{}, err
	}
	if _, err := rand.Read(sBytes); err != nil {
		return PKCEChallenge{}, err
	}
	verifier := base64.RawURLEncoding.EncodeToString(vBytes)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	state := base64.RawURLEncoding.EncodeToString(sBytes)
	redirectURI := fmt.Sprintf("http://127.0.0.1:%d/oauth2/callback", loopbackPort)

	q := url.Values{}
	q.Set("client_id", clientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("response_type", "code")
	q.Set("scope", GmailReadOnlyScope)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	q.Set("access_type", "offline")
	q.Set("state", state)

	return PKCEChallenge{
		Verifier:    verifier,
		Challenge:   challenge,
		State:       state,
		RedirectURI: redirectURI,
		AuthURL:     "https://accounts.google.com/o/oauth2/v2/auth?" + q.Encode(),
	}, nil
}

// EmployerAlias builds a deterministic Gmail plus-alias like `vikas+jobs-stripe@gmail.com` (Section 10 #1).
func EmployerAlias(baseEmail, companyName string) string {
	parts := strings.Split(strings.TrimSpace(baseEmail), "@")
	if len(parts) != 2 {
		return baseEmail
	}
	slug := dedup.NormalizeCompany(companyName)
	if slug == "" {
		return baseEmail
	}
	local := strings.Split(parts[0], "+")[0]
	return fmt.Sprintf("%s+jobs-%s@%s", local, slug, parts[1])
}

type IncomingEmail struct {
	MessageID  string
	FromDomain string
	ToAddress  string
	Subject    string
	Body       string
	ReceivedAt time.Time
}

type EmailClassification string

const (
	EmailOTPOrVerify   EmailClassification = "verification"
	EmailConfirmation  EmailClassification = "application_confirmation"
	EmailInterview     EmailClassification = "interview_invite"
	EmailRejection     EmailClassification = "rejection_likely"
	EmailJobAlert      EmailClassification = "job_alert"
	EmailUnclassified  EmailClassification = "other"
)

// ExtractOTP extracts an OTP using deterministic regex ONLY (never sent to LLM — Section 10).
func ExtractOTP(subject, body string) (string, bool) {
	combined := subject + "\n" + body
	for _, re := range otpPatterns {
		if m := re.FindStringSubmatch(combined); len(m) >= 2 {
			return m[1], true
		}
	}
	return "", false
}

// ExtractAllowedVerificationLinks returns only verification links whose domain is on allowedDomains (Section 10 #4).
func ExtractAllowedVerificationLinks(body string, allowedDomains []string) []string {
	rawLinks := linkPattern.FindAllString(body, -1)
	var safe []string
	for _, raw := range rawLinks {
		u, err := url.Parse(raw)
		if err != nil || u.Hostname() == "" {
			continue
		}
		host := strings.ToLower(u.Hostname())
		for _, allow := range allowedDomains {
			al := strings.ToLower(strings.TrimSpace(allow))
			if al != "" && (host == al || strings.HasSuffix(host, "."+al)) {
				safe = append(safe, raw)
				break
			}
		}
	}
	return safe
}

// ClassifyEmail identifies confirmations (strong evidence!), interview invites, rejections, and job alerts.
func ClassifyEmail(msg IncomingEmail, companyName, jobTitle string) EmailClassification {
	text := strings.ToLower(msg.Subject + " " + msg.Body)
	if _, ok := ExtractOTP(msg.Subject, msg.Body); ok {
		return EmailOTPOrVerify
	}
	if strings.Contains(text, "job alert") || strings.Contains(text, "new jobs matching") {
		return EmailJobAlert
	}
	compMatched := companyName != "" && strings.Contains(text, strings.ToLower(companyName))
	if compMatched && (strings.Contains(text, "thank you for applying") ||
		strings.Contains(text, "application received") ||
		strings.Contains(text, "we received your application")) {
		return EmailConfirmation
	}
	if compMatched && (strings.Contains(text, "schedule an interview") ||
		strings.Contains(text, "invitation to interview") ||
		strings.Contains(text, "speak with our team")) {
		return EmailInterview
	}
	if compMatched && (strings.Contains(text, "unfortunately") ||
		strings.Contains(text, "not moving forward") ||
		strings.Contains(text, "other candidates")) {
		return EmailRejection
	}
	return EmailUnclassified
}

// VerificationCoordinator enforces Section 10 rules:
// - Adaptive polling interval: 7s when at least one workflow waits, 15m otherwise.
// - At most ONE active verification per employer at a time.
// - Matches email only if received_at >= trigger_time, expected sender domain, and company match.
// - Single-use in-memory OTP delivery (wiped immediately upon consumption).
type VerificationCoordinator struct {
	mu      sync.Mutex
	active  map[string]pendingWait // normCompany -> pendingWait
	otpOnce map[int64]string       // applicationID -> ephemeral single-use OTP
}

type pendingWait struct {
	ApplicationID  int64
	CompanyNorm    string
	ExpectedDomain string
	TriggeredAt    time.Time
}

func NewVerificationCoordinator() *VerificationCoordinator {
	return &VerificationCoordinator{
		active:  make(map[string]pendingWait),
		otpOnce: make(map[int64]string),
	}
}

func (vc *VerificationCoordinator) PollInterval() time.Duration {
	vc.mu.Lock()
	defer vc.mu.Unlock()
	if len(vc.active) > 0 {
		return 7 * time.Second
	}
	return 15 * time.Minute
}

func (vc *VerificationCoordinator) BeginWait(appID int64, companyName, expectedDomain string) error {
	vc.mu.Lock()
	defer vc.mu.Unlock()
	norm := dedup.NormalizeCompany(companyName)
	if ex, exists := vc.active[norm]; exists && ex.ApplicationID != appID {
		return fmt.Errorf("verification already active for employer '%s' (application %d): Section 10 allows only 1 at a time", companyName, ex.ApplicationID)
	}
	vc.active[norm] = pendingWait{
		ApplicationID:  appID,
		CompanyNorm:    norm,
		ExpectedDomain: strings.ToLower(expectedDomain),
		TriggeredAt:    time.Now().UTC(),
	}
	return nil
}

func (vc *VerificationCoordinator) EndWait(companyName string, appID int64) {
	vc.mu.Lock()
	defer vc.mu.Unlock()
	delete(vc.active, dedup.NormalizeCompany(companyName))
	delete(vc.otpOnce, appID)
}

// MatchIncomingOTP matches an incoming email against waiting applications, returning ErrAmbiguous if 2+ match.
func (vc *VerificationCoordinator) MatchIncomingOTP(msg IncomingEmail) (appID int64, err error) {
	otp, ok := ExtractOTP(msg.Subject, msg.Body)
	if !ok {
		return 0, errors.New("no OTP in message")
	}

	vc.mu.Lock()
	defer vc.mu.Unlock()

	var matches []pendingWait
	from := strings.ToLower(msg.FromDomain)
	bodyLower := strings.ToLower(msg.Subject + " " + msg.Body + " " + msg.ToAddress)

	for _, w := range vc.active {
		if msg.ReceivedAt.Before(w.TriggeredAt) {
			continue
		}
		domainOK := w.ExpectedDomain == "" || from == w.ExpectedDomain || strings.HasSuffix(from, "."+w.ExpectedDomain)
		companyOK := strings.Contains(bodyLower, w.CompanyNorm)
		if domainOK && companyOK {
			matches = append(matches, w)
		}
	}
	if len(matches) == 0 {
		return 0, errors.New("no waiting workflow matched email timestamp/domain/company")
	}
	if len(matches) > 1 {
		return 0, errors.New("ambiguous email matched multiple applications — escalate to manual queue (Section 10 #3)")
	}
	vc.otpOnce[matches[0].ApplicationID] = otp
	return matches[0].ApplicationID, nil
}

// ConsumeOTP returns the OTP once and immediately wipes it from memory (Section 10).
func (vc *VerificationCoordinator) ConsumeOTP(appID int64) (string, bool) {
	vc.mu.Lock()
	defer vc.mu.Unlock()
	code, ok := vc.otpOnce[appID]
	delete(vc.otpOnce, appID)
	return code, ok
}
