package main

import "testing"

func TestMailgunInboxConfig(t *testing.T) {
	env := func(kv map[string]string) func(string) string { return func(k string) string { return kv[k] } }
	const url = "postgres://herald@localhost/herald"
	c, err := loadConfig(env(map[string]string{"HERALD_DATABASE_URL": url}))
	if err != nil || c.mailgunInboxInterval != 24*60*60*1000000000 || c.mailgunInboxBaseURL != "https://api.mailgun.net" {
		t.Fatalf("defaults: %+v err=%v", c, err)
	}
	if _, err := loadConfig(env(map[string]string{"HERALD_DATABASE_URL": url, "HERALD_MAILGUN_INBOX_API_KEY": "key"})); err == nil {
		t.Fatal("api key without from accepted")
	}
	if _, err := loadConfig(env(map[string]string{"HERALD_DATABASE_URL": url, "HERALD_MAILGUN_INBOX_FROM": "seed@example.com"})); err == nil {
		t.Fatal("from without api key accepted")
	}
	if _, err := loadConfig(env(map[string]string{"HERALD_DATABASE_URL": url, "HERALD_MAILGUN_INBOX_API_KEY": "key", "HERALD_MAILGUN_INBOX_FROM": "seed@example.com", "HERALD_MAILGUN_INBOX_BASE_URL": "ftp://bad"})); err == nil {
		t.Fatal("non-http base URL accepted")
	}
	if _, err := loadConfig(env(map[string]string{"HERALD_DATABASE_URL": url, "HERALD_MAILGUN_INBOX_API_KEY": "key", "HERALD_MAILGUN_INBOX_FROM": "seed@example.com", "HERALD_MAILGUN_INBOX_INTERVAL": "30s"})); err == nil {
		t.Fatal("interval under 1m accepted")
	}
	c, err = loadConfig(env(map[string]string{
		"HERALD_DATABASE_URL":            url,
		"HERALD_MAILGUN_INBOX_API_KEY":   "key",
		"HERALD_MAILGUN_INBOX_FROM":      "seed@example.com",
		"HERALD_MAILGUN_INBOX_BASE_URL":  "https://api.eu.mailgun.net/",
		"HERALD_MAILGUN_INBOX_INTERVAL":  "12h",
		"HERALD_MAILGUN_INBOX_SEED_LIST": "list-1",
		"HERALD_MAILGUN_INBOX_SUBJECT":   "Placement",
	}))
	if err != nil || c.mailgunInboxBaseURL != "https://api.eu.mailgun.net" || c.mailgunInboxInterval.Hours() != 12 || c.mailgunInboxSeedList != "list-1" || c.mailgunInboxSubject != "Placement" {
		t.Fatalf("configured: %+v err=%v", c, err)
	}
}
