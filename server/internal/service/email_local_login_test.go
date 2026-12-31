package service

import (
	"testing"

	"github.com/resend/resend-go/v2"
)

func TestEmailServiceUsesLogDelivery(t *testing.T) {
	for _, tt := range []struct {
		name    string
		service *EmailService
		want    bool
	}{
		{"missing service", nil, false},
		{"no provider", &EmailService{}, true},
		{"custom delivery", &EmailService{codeSender: func(string, string) error { return nil }}, false},
		{"SMTP configured", &EmailService{smtpHost: "smtp.example.test"}, false},
		{"Resend configured", &EmailService{client: &resend.Client{}}, false},
		{"both configured", &EmailService{smtpHost: "smtp.example.test", client: &resend.Client{}}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.service.UsesLogDelivery(); got != tt.want {
				t.Fatalf("UsesLogDelivery() = %v, want %v", got, tt.want)
			}
		})
	}
}
