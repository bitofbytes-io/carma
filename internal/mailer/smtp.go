package mailer

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"strings"
	"time"

	"github.com/bitofbytes-io/carma/internal/config"
	"github.com/google/uuid"
)

const defaultTimeout = 15 * time.Second

type Message struct {
	Recipients []string
	Subject    string
	Body       string
}

type Sender interface {
	Send(context.Context, Message) (string, error)
}

// SMTPStatusError preserves only protocol status metadata. Relay response text is
// deliberately excluded because it can echo an envelope recipient address.
type SMTPStatusError struct {
	Operation string
	Code      int
	Class     int
}

func (e *SMTPStatusError) Error() string {
	if e.Code == 0 {
		return e.Operation + ": SMTP status unavailable"
	}
	return fmt.Sprintf("%s: SMTP status %d (class %dxx)", e.Operation, e.Code, e.Class)
}

// FinalDataReply identifies an error after submitting the message body.
const FinalDataReply = "SMTP message rejected"

// DeliveryUncertain reports loss of the final acknowledgement after DATA.
// An explicit rejection is safe to retry, as are failures before DATA.
func DeliveryUncertain(err error) bool {
	var status *SMTPStatusError
	return errors.As(err, &status) && status.Operation == FinalDataReply && status.Code == 0
}

type SMTP struct {
	address, host, username, password, fromAddress, fromName string
	timeout                                                  time.Duration
	now                                                      func() time.Time
	newID                                                    func() string
	tlsConfig                                                *tls.Config
}

// FromConfig uses the same relay and sender identity for scheduled and manual runs.
func FromConfig(cfg config.ReminderEmail) (*SMTP, error) {
	return NewSMTP(cfg.SMTPHost, cfg.SMTPUsername, cfg.SMTPPassword, cfg.FromAddress, cfg.FromName)
}

func NewSMTP(address, username, password, fromAddress, fromName string) (*SMTP, error) {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return nil, fmt.Errorf("SMTP address: %w", err)
	}
	return &SMTP{
		address: address, host: host, username: username, password: password,
		fromAddress: fromAddress, fromName: fromName, timeout: defaultTimeout,
		now: time.Now, newID: func() string { return uuid.NewString() },
		tlsConfig: &tls.Config{MinVersion: tls.VersionTLS12},
	}, nil
}

func (s *SMTP) Send(ctx context.Context, message Message) (messageID string, err error) {
	if len(message.Recipients) == 0 {
		return "", errors.New("SMTP message has no recipients")
	}
	if strings.ContainsAny(message.Subject, "\r\n") {
		return "", errors.New("SMTP subject contains an invalid newline")
	}
	dialer := net.Dialer{Timeout: s.timeout}
	raw, err := dialer.DialContext(ctx, "tcp", s.address)
	if err != nil {
		return "", fmt.Errorf("SMTP connect: %w", err)
	}
	defer func() { _ = raw.Close() }()
	deadline := s.now().Add(s.timeout)
	if contextDeadline, ok := ctx.Deadline(); ok && contextDeadline.Before(deadline) {
		deadline = contextDeadline
	}
	if err = raw.SetDeadline(deadline); err != nil {
		return "", fmt.Errorf("SMTP deadline: %w", err)
	}
	stopClose := context.AfterFunc(ctx, func() { _ = raw.Close() })
	defer stopClose()

	tlsConfiguration := s.tlsConfig.Clone()
	if tlsConfiguration.ServerName == "" {
		tlsConfiguration.ServerName = s.host
	}
	tlsConnection := tls.Client(raw, tlsConfiguration)
	if err = tlsConnection.HandshakeContext(ctx); err != nil {
		return "", fmt.Errorf("SMTP TLS handshake: %w", err)
	}
	client, err := smtp.NewClient(tlsConnection, s.host)
	if err != nil {
		return "", fmt.Errorf("SMTP greeting: %w", err)
	}
	defer func() { _ = client.Close() }()
	if err = client.Auth(smtp.PlainAuth("", s.username, s.password, s.host)); err != nil {
		return "", fmt.Errorf("SMTP authentication: %w", err)
	}
	if err = client.Mail(s.fromAddress); err != nil {
		return "", fmt.Errorf("SMTP sender: %w", err)
	}
	for _, recipient := range message.Recipients {
		if err = client.Rcpt(recipient); err != nil {
			statusErr := sanitizedSMTPStatusError("SMTP recipient rejected", err)
			// Cancel the entire envelope transaction. Even recipients accepted
			// before this rejection receive nothing because DATA is never sent.
			_ = client.Reset()
			return "", statusErr
		}
	}
	messageID = fmt.Sprintf("<%s@%s>", s.newID(), messageIDDomain(s.fromAddress))
	data, err := client.Data()
	if err != nil {
		return "", sanitizedSMTPStatusError("SMTP DATA rejected", err)
	}
	if err = writeMessage(data, s.now(), s.fromName, s.fromAddress, messageID, message); err != nil {
		// Abort the session without submitting a partial message.
		return "", err
	}
	if err = data.Close(); err != nil {
		status := sanitizedSMTPStatusError(FinalDataReply, err)
		if DeliveryUncertain(status) {
			return messageID, status
		}
		return "", status
	}
	// DATA completion is the SMTP acceptance point. A subsequent QUIT failure
	// must not turn an accepted message into an unaudited retry.
	_ = client.Quit()
	return messageID, nil
}

func sanitizedSMTPStatusError(operation string, err error) error {
	var protocolError *textproto.Error
	if errors.As(err, &protocolError) {
		return &SMTPStatusError{Operation: operation, Code: protocolError.Code, Class: protocolError.Code / 100}
	}
	return &SMTPStatusError{Operation: operation}
}

func writeMessage(writer io.Writer, now time.Time, fromName, fromAddress, messageID string, message Message) error {
	buffer := bufio.NewWriter(writer)
	from := (&mail.Address{Name: fromName, Address: fromAddress}).String()
	headers := []string{
		"From: " + from,
		"To: undisclosed-recipients:;",
		"Date: " + now.UTC().Format(time.RFC1123Z),
		"Message-ID: " + messageID,
		"Subject: " + message.Subject,
		"MIME-Version: 1.0",
		"Content-Type: text/plain; charset=UTF-8",
		"Content-Transfer-Encoding: 8bit",
	}
	for _, header := range headers {
		if _, err := fmt.Fprintf(buffer, "%s\r\n", header); err != nil {
			return fmt.Errorf("write SMTP headers: %w", err)
		}
	}
	if _, err := fmt.Fprintf(buffer, "\r\n%s", normalizeCRLF(message.Body)); err != nil {
		return fmt.Errorf("write SMTP body: %w", err)
	}
	if err := buffer.Flush(); err != nil {
		return fmt.Errorf("flush SMTP message: %w", err)
	}
	return nil
}

func normalizeCRLF(value string) string {
	value = strings.ReplaceAll(value, "\r\n", "\n")
	value = strings.ReplaceAll(value, "\r", "\n")
	return strings.ReplaceAll(value, "\n", "\r\n")
}

func messageIDDomain(address string) string {
	if parsed, err := mail.ParseAddress(address); err == nil {
		if _, domain, found := strings.Cut(parsed.Address, "@"); found && domain != "" {
			return domain
		}
	}
	return "localhost"
}
