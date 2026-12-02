//go:build personal

package service

import "errors"

type EmailService struct{}

func NewEmailService() *EmailService { return &EmailService{} }

func (*EmailService) SendVerificationCode(string, string) error {
	return errors.New("email unavailable in personal edition")
}

func (*EmailService) SendInvitationEmail(string, string, string, string) error {
	return errors.New("invitations unavailable in personal edition")
}
