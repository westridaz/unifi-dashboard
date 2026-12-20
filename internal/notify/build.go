package notify

import (
	"fmt"

	"github.com/westridaz/unifi-dashboard/internal/config"
)

// FromConfig builds the channels that are filled in, and reports any that
// are half filled in.
func FromConfig(c config.Notify) ([]Sender, []error) {
	var s []Sender
	var errs []error
	if c.NtfyURL != "" {
		s = append(s, Ntfy{URL: c.NtfyURL, Token: c.NtfyToken})
	}
	switch {
	case c.TelegramToken != "" && c.TelegramChat != "":
		s = append(s, Telegram{Token: c.TelegramToken, Chat: c.TelegramChat})
	case c.TelegramToken != "" || c.TelegramChat != "":
		errs = append(errs, fmt.Errorf("telegram needs both NOTIFY_TELEGRAM_TOKEN and NOTIFY_TELEGRAM_CHAT"))
	}
	switch {
	case c.SMTPHost != "" && c.SMTPFrom != "" && len(c.SMTPTo) > 0:
		s = append(s, Email{Host: c.SMTPHost, Port: c.SMTPPort, User: c.SMTPUser, Pass: c.SMTPPass, From: c.SMTPFrom, To: c.SMTPTo, Security: c.SMTPSecure})
	case c.SMTPHost != "" || len(c.SMTPTo) > 0:
		errs = append(errs, fmt.Errorf("e-mail needs NOTIFY_SMTP_HOST, NOTIFY_SMTP_FROM and NOTIFY_SMTP_TO"))
	}
	if c.AppriseURL != "" {
		s = append(s, Apprise{URL: c.AppriseURL, URLs: c.AppriseURLs, Tag: c.AppriseTag})
	}
	if c.WebhookURL != "" {
		s = append(s, Webhook{URL: c.WebhookURL})
	}
	return s, errs
}
