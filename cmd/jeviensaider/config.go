package main

import (
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"

	"jeviensaider/internal/mail"
	"jeviensaider/internal/store"
	"jeviensaider/internal/web"
)

// config is the server's configuration, read from flags and environment
// variables (a flag overrides its variable).
type config struct {
	addr           string
	dbPath         string
	keyPath        string // server key; default: next to the database
	baseURL        string // without a trailing slash
	trustProxy     bool
	createPassword string          // empty: anyone who passes the anti-spam (and confirms by e-mail) can create events
	retention      store.Retention // from -retention-days and -retention-max-days
	smtp           *mail.Config
	mailLimits     web.MailLimits
	healthcheck    bool // only check a running server's health and exit
}

const usage = `Usage:
  jeviensaider [flags]           run the web server
  jeviensaider events <command>  super-admin tool: list, show, delete events (see "jeviensaider events help")
  jeviensaider mail-test <addr>  send a test e-mail with the SMTP settings

Flags:
`

// loadConfig reads the server's configuration. Any invalid value is an
// error: nothing silently falls back to a default.
func loadConfig(args []string) (*config, error) {
	trustProxy, err := boolFromEnv("JEVIENSAIDER_TRUST_PROXY", false)
	if err != nil {
		return nil, err
	}
	retention, err := retentionFromEnv()
	if err != nil {
		return nil, err
	}
	retentionMax, err := retentionMaxFromEnv()
	if err != nil {
		return nil, err
	}

	c := &config{}
	var retentionDays, retentionMaxDays int
	fs := flag.NewFlagSet("jeviensaider", flag.ExitOnError)
	fs.Usage = func() {
		fmt.Fprint(fs.Output(), usage)
		fs.PrintDefaults()
	}
	fs.StringVar(&c.addr, "addr", env("JEVIENSAIDER_ADDR", ":8080"), "listen address (env JEVIENSAIDER_ADDR)")
	fs.StringVar(&c.dbPath, "db", env("JEVIENSAIDER_DB", "jeviensaider.db"), "SQLite database file (env JEVIENSAIDER_DB)")
	fs.StringVar(&c.keyPath, "key", env("JEVIENSAIDER_KEY_FILE", ""), "server key file, made on first start (default: the database file + .key) (env JEVIENSAIDER_KEY_FILE)")
	fs.StringVar(&c.baseURL, "base-url", env("JEVIENSAIDER_BASE_URL", ""), "public URL, e.g. https://jeviensaider.example.org (env JEVIENSAIDER_BASE_URL)")
	fs.BoolVar(&c.trustProxy, "trust-proxy", trustProxy, "trust X-Forwarded-* headers from a reverse proxy (env JEVIENSAIDER_TRUST_PROXY)")
	fs.IntVar(&retentionDays, "retention-days", retention, "delete events this many days after their last day of activity when the organiser chose none, 0 to keep them forever (env JEVIENSAIDER_RETENTION_DAYS)")
	fs.IntVar(&retentionMaxDays, "retention-max-days", retentionMax, "longest period an organiser can choose; 0: 180 days, or -retention-days if that is longer (env JEVIENSAIDER_RETENTION_MAX_DAYS)")
	fs.BoolVar(&c.healthcheck, "healthcheck", false, "query /healthz on the listen address and exit 0 if healthy (for container health checks)")
	fs.Parse(args)
	c.baseURL = strings.TrimRight(c.baseURL, "/")
	if c.keyPath == "" {
		c.keyPath = c.dbPath + ".key"
	}
	if c.retention, err = store.NewRetention(retentionDays, retentionMaxDays); err != nil {
		return nil, err
	}

	// The passwords are only read from the environment, so that they never
	// show up in `ps` output.
	c.createPassword = os.Getenv("JEVIENSAIDER_CREATE_PASSWORD")
	if c.smtp, err = smtpFromEnv(c.baseURL); err != nil {
		return nil, err
	}
	if _, err := boolFromEnv("JEVIENSAIDER_OPEN_CREATION", false); err != nil {
		return nil, err // no longer used, but a typo there is still a typo
	}
	if c.mailLimits, err = mailLimitsFromEnv(); err != nil {
		return nil, err
	}
	return c, nil
}

// boolFromEnv reads a true/false environment variable; unset or empty means
// def.
func boolFromEnv(key string, def bool) (bool, error) {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return def, nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return false, fmt.Errorf("%s=%q: use true or false", key, v)
	}
	return b, nil
}
