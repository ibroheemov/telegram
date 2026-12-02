package auth

import (
	"context"
	"fmt"
	"log/slog"
	"net/smtp"
	"strconv"
)

type Mailer interface {
	SendCode(ctx context.Context, to, code string) error
}

// LogMailer writes codes to the log instead of sending email. Dev only.
type LogMailer struct{ Log *slog.Logger }

func (m LogMailer) SendCode(_ context.Context, to, code string) error {
	m.Log.Info("login code (dev mailer)", "to", to, "code", code)
	return nil
}

type SMTPMailer struct {
	Host, User, Pass, From string
	Port                   int
}

func (m SMTPMailer) SendCode(_ context.Context, to, code string) error {
	msg := fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: Your Jamgram login code\r\nContent-Type: text/plain; charset=utf-8\r\n\r\nYour Jamgram login code is %s\r\nIt expires in 10 minutes. If you did not request it, ignore this email.\r\n", m.From, to, code)
	var a smtp.Auth
	if m.User != "" {
		a = smtp.PlainAuth("", m.User, m.Pass, m.Host)
	}
	return smtp.SendMail(m.Host+":"+strconv.Itoa(m.Port), a, m.From, []string{to}, []byte(msg))
}
