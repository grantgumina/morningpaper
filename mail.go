package main

import (
	"bytes"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"os"
	"strings"
	"time"
)

// Mailer sends through Gmail or any server that offers STARTTLS. Its settings
// come from the environment, so no password is ever in the config or the code.
type Mailer struct {
	Host, User, Password string
	Kindle               []string
}

func mailerFromEnv() (*Mailer, error) {
	m := &Mailer{
		Host: strings.TrimSpace(os.Getenv("SMTP_HOST")),
		User: strings.TrimSpace(os.Getenv("SMTP_USER")),
		// Google shows app passwords in groups of four with spaces between.
		Password: strings.ReplaceAll(os.Getenv("SMTP_PASSWORD"), " ", ""),
	}
	if m.Host == "" {
		m.Host = "smtp.gmail.com:587"
	}
	var missing []string
	if m.Password == "" {
		missing = append(missing, "SMTP_PASSWORD")
	}
	if a, err := mail.ParseAddress(m.User); err != nil {
		missing = append(missing, "SMTP_USER")
	} else {
		m.User = a.Address
	}
	list, err := mail.ParseAddressList(os.Getenv("KINDLE_EMAIL"))
	if err != nil {
		missing = append(missing, "KINDLE_EMAIL")
	}
	for _, a := range list {
		m.Kindle = append(m.Kindle, a.Address)
	}
	if missing != nil {
		return nil, fmt.Errorf("not set, or not valid: %s (see README.md)", strings.Join(missing, ", "))
	}
	return m, nil
}

const maxMail = 25 << 20 // Gmail's limit for a whole message

// message builds the mail. file may be nil for a plain note.
func (m *Mailer) message(to []string, subject, text, name string, file []byte) []byte {
	var b bytes.Buffer
	host, _, _ := strings.Cut(m.Host, ":")
	fmt.Fprintf(&b, "From: %s\r\nTo: %s\r\nSubject: %s\r\nDate: %s\r\nMessage-ID: <%d.morningpaper@%s>\r\nMIME-Version: 1.0\r\n",
		m.User, strings.Join(to, ", "), mime.QEncoding.Encode("utf-8", subject), time.Now().Format(time.RFC1123Z), time.Now().UnixNano(), host)
	encode := func(p []byte) {
		s := base64.StdEncoding.EncodeToString(p)
		for len(s) > 76 {
			b.WriteString(s[:76] + "\r\n")
			s = s[76:]
		}
		b.WriteString(s + "\r\n")
	}
	const plain = "Content-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: base64\r\n\r\n"
	if file == nil {
		b.WriteString(plain)
		encode([]byte(text))
		return b.Bytes()
	}
	const mark = "=_morningpaper_part"
	fmt.Fprintf(&b, "Content-Type: multipart/mixed; boundary=\"%s\"\r\n\r\n--%s\r\n%s", mark, mark, plain)
	encode([]byte(text))
	fmt.Fprintf(&b, "--%s\r\nContent-Type: application/epub+zip; name=\"%s\"\r\nContent-Disposition: attachment; filename=\"%s\"\r\nContent-Transfer-Encoding: base64\r\n\r\n", mark, name, name)
	encode(file)
	fmt.Fprintf(&b, "--%s--\r\n", mark)
	return b.Bytes()
}

func (m *Mailer) send(to []string, msg []byte) error {
	if len(msg) > maxMail {
		return fmt.Errorf("the mail is %d MB, over the 25 MB limit", len(msg)>>20)
	}
	host, _, err := net.SplitHostPort(m.Host)
	if err != nil {
		return fmt.Errorf("SMTP_HOST: %w", err)
	}
	conn, err := net.DialTimeout("tcp", m.Host, 30*time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Minute))
	c, err := smtp.NewClient(conn, host)
	if err != nil {
		return err
	}
	if ok, _ := c.Extension("STARTTLS"); ok {
		if err := c.StartTLS(&tls.Config{ServerName: host}); err != nil {
			return err
		}
	}
	// PlainAuth refuses to send the password over an unencrypted connection.
	if err := c.Auth(smtp.PlainAuth("", m.User, m.Password, host)); err != nil {
		return fmt.Errorf("sign-in failed: %w", err)
	}
	if err := c.Mail(m.User); err != nil {
		return err
	}
	for _, a := range to {
		if err := c.Rcpt(a); err != nil {
			return err
		}
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(msg); err != nil {
		return err
	}
	if err := w.Close(); err != nil { // the server accepts or refuses the mail here
		return err
	}
	c.Quit() // the mail is already accepted, so a failed goodbye doesn't matter
	return nil
}

var errAlreadySent = errors.New("today's issue was already sent (use -again to send another)")
