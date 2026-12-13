package main

import (
	"strings"
	"testing"
)

func TestSMTPFromEnv(t *testing.T) {
	clear := func() {
		for _, k := range []string{"HOST", "PORT", "TLS", "USERNAME", "PASSWORD", "FROM"} {
			t.Setenv("JEVIENSAIDER_SMTP_"+k, "")
		}
	}
	clear()
	if cfg, err := smtpFromEnv("https://jeviensaider.fr"); cfg != nil || err != nil {
		t.Errorf("no host: %+v %v", cfg, err)
	}

	t.Setenv("JEVIENSAIDER_SMTP_HOST", "smtp.example.org")
	if _, err := smtpFromEnv(""); err == nil || !strings.Contains(err.Error(), "JEVIENSAIDER_BASE_URL") {
		t.Errorf("missing base URL: %v", err)
	}
	cfg, err := smtpFromEnv("https://jeviensaider.fr")
	if err != nil || cfg.Port != 587 || cfg.TLS != "starttls" || !strings.Contains(cfg.From, "noreply@jeviensaider.fr") {
		t.Errorf("defaults: %+v %v", cfg, err)
	}

	t.Setenv("JEVIENSAIDER_SMTP_PORT", "465")
	t.Setenv("JEVIENSAIDER_SMTP_USERNAME", "apikey")
	t.Setenv("JEVIENSAIDER_SMTP_PASSWORD", "s3cret")
	t.Setenv("JEVIENSAIDER_SMTP_FROM", "Asso <asso@example.org>")
	cfg, err = smtpFromEnv("https://jeviensaider.fr")
	if err != nil || cfg.TLS != "tls" || cfg.Username != "apikey" || cfg.Password != "s3cret" || cfg.From != `"Asso" <asso@example.org>` {
		t.Errorf("explicit: %+v %v", cfg, err)
	}

	t.Setenv("JEVIENSAIDER_SMTP_PORT", "smtp")
	if _, err := smtpFromEnv("https://jeviensaider.fr"); err == nil {
		t.Error("bad port accepted")
	}
	t.Setenv("JEVIENSAIDER_SMTP_PORT", "25")
	t.Setenv("JEVIENSAIDER_SMTP_TLS", "none")
	if _, err := smtpFromEnv("https://jeviensaider.fr"); err == nil {
		t.Error("password over an unencrypted connection accepted")
	}
}

// E-mails no longer need a creation password: creating an event needs the
// anti-spam checks and a confirmation by e-mail.
func TestMailWithoutCreatePassword(t *testing.T) {
	t.Setenv("JEVIENSAIDER_CREATE_PASSWORD", "")
	t.Setenv("JEVIENSAIDER_OPEN_CREATION", "")
	t.Setenv("JEVIENSAIDER_BASE_URL", "https://jeviensaider.fr")
	t.Setenv("JEVIENSAIDER_SMTP_HOST", "smtp.example.org")
	c, err := loadConfig(nil)
	if err != nil || c.smtp == nil || c.createPassword != "" {
		t.Fatalf("%+v %v", c, err)
	}
}
