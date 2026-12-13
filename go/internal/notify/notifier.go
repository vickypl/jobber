package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"jobber/internal/config"
	"jobber/internal/redact"
	"jobber/internal/store"
)

type Notifier struct {
	cfg    *config.AppConfig
	client *http.Client
}

func New(cfg *config.AppConfig) *Notifier {
	return &Notifier{
		cfg:    cfg,
		client: &http.Client{Timeout: 5 * time.Second},
	}
}

// AlertManualTask notifies the user via structured redacted console log and optional Telegram message (Section 5).
func (n *Notifier) AlertManualTask(ctx context.Context, task store.ManualTask) {
	safePrompt := redact.Text(task.Prompt)
	slog.Info("MANUAL_QUEUE_TASK",
		"task_id", task.ID,
		"application_id", task.ApplicationID,
		"company", task.CompanyName,
		"reason", task.Reason,
		"prompt", safePrompt,
	)

	if n.cfg.Env.TelegramBotToken != "" && n.cfg.Env.TelegramChatID != "" {
		msg := fmt.Sprintf("[Jobber Manual Queue #%d]\nCompany: %s\nRole: %s\nReason: %s\nAction: %s",
			task.ID, task.CompanyName, task.JobTitle, task.Reason, safePrompt)
		payload, _ := json.Marshal(map[string]string{
			"chat_id": n.cfg.Env.TelegramChatID,
			"text":    msg,
		})
		endpoint := fmt.Sprintf("https://api.telegram.org/bot%s/sendMessage", n.cfg.Env.TelegramBotToken)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
		if err == nil {
			req.Header.Set("Content-Type", "application/json")
			resp, err := n.client.Do(req)
			if err == nil {
				_ = resp.Body.Close()
			}
		}
	}
}
