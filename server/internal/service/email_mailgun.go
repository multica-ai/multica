package service

import (
	"bytes"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
)

// Keep the API key on Mailgun's regional hosts, even on redirects.
type mailgunSender struct {
	client    *http.Client
	apiKey    string
	endpoint  string
	configErr error
}

var mailgunDomain = regexp.MustCompile(`(?i)^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$`)

// A partial configuration is an error. Falling back to DEV mode would
// write sign-in codes to stdout when the operator expects email delivery.
func newMailgunSender() (*mailgunSender, string) {
	key := strings.TrimSpace(os.Getenv("MAILGUN_API_KEY"))
	domain := strings.TrimSpace(os.Getenv("MAILGUN_DOMAIN"))
	if key == "" && domain == "" {
		return nil, ""
	}
	from := strings.TrimSpace(os.Getenv("MAILGUN_FROM_EMAIL"))
	if from == "" {
		from = "noreply@" + domain
	}
	m := &mailgunSender{apiKey: key, client: &http.Client{
		Timeout:       30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
	switch strings.ToLower(strings.TrimSpace(os.Getenv("MAILGUN_REGION"))) {
	case "", "us":
		m.endpoint = "https://api.mailgun.net/v3/" + domain + "/messages"
	case "eu":
		m.endpoint = "https://api.eu.mailgun.net/v3/" + domain + "/messages"
	default:
		m.configErr = errors.New("MAILGUN_REGION must be us or eu")
	}
	if key == "" {
		m.configErr = errors.New("MAILGUN_API_KEY is required when MAILGUN_DOMAIN is set")
	} else if len(domain) > 253 || !mailgunDomain.MatchString(domain) {
		m.configErr = errors.New("MAILGUN_DOMAIN must be a valid sending domain")
	}
	return m, from
}

func (m *mailgunSender) send(from string, msg OutboundEmail) error {
	if m.configErr != nil {
		return m.configErr
	}
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	for key, value := range map[string]string{
		"from": from, "to": msg.To, "subject": msg.Subject, "html": msg.HTML,
	} {
		if err := form.WriteField(key, value); err != nil {
			return err
		}
	}
	if err := form.Close(); err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, m.endpoint, &body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", form.FormDataContentType())
	req.SetBasicAuth("api", m.apiKey)
	resp, err := m.client.Do(req)
	if err != nil {
		return fmt.Errorf("mailgun send: %w", err)
	}
	defer resp.Body.Close()
	// Provider error bodies can echo the recipient or the verification code.
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("mailgun send: HTTP %d", resp.StatusCode)
	}
	return nil
}
