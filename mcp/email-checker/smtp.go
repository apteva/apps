package main

import (
	"context"
	"errors"
	"net"
	"net/smtp"
	"os"
	"strings"
	"time"
)

// Reserve time for a backup if the primary stalls. All attempts, including
// the control recipient, share the caller's single SMTP deadline.
func (v localVerifier) checkSMTP(parent context.Context, email string, routes mailRoutes, timeout time.Duration) SMTPProbe {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	ctx, cancel := context.WithTimeout(parent, min(timeout, 60*time.Second))
	defer cancel()
	result := SMTPProbe{Checked: true, Email: email, Informative: boolPtr(false)}
	suffix := email[strings.LastIndexByte(email, '@'):]
	local := v.randomLocal()
	control := local[max(0, len(local)+len(suffix)-254):] + suffix
	// A very short control could easily be a real mailbox.
	if len(control)-len(suffix) < 12 || strings.EqualFold(email, control) {
		control = ""
	}
	rejects := 0
	var blocked *SMTPAttempt
	result.Retryable = routes.incomplete
	for i, route := range routes.targets {
		if ctx.Err() != nil {
			result.Retryable = true
			break
		}
		deadline, _ := ctx.Deadline()
		budget := time.Until(deadline)
		if i+1 < len(routes.targets) {
			budget = budget * 2 / 3
		}
		attemptCtx, stop := context.WithTimeout(ctx, budget)
		attempt, catch := v.probeHost(attemptCtx, route, email, control)
		stop()
		attempt.MX, attempt.Kind = route.host, "recipient"
		result.Attempts = append(result.Attempts, attempt)
		result.setReply(attempt)
		switch attempt.Status {
		case "ok":
			if catch != nil {
				catch.MX, catch.Kind = route.host, "catch_all"
				result.Attempts = append(result.Attempts, *catch)
			}
			if rejects > 0 {
				result.RcptStatus = "conflict"
				result.Note = "Mail servers disagreed about the recipient. Review the address before sending."
				return result
			}
			result.Retryable = false
			switch {
			case catch != nil && catch.Status == "ok":
				result.RcptStatus = "catch_all"
				result.CatchAll = boolPtr(true)
				result.Note = "The server also accepted a random address. The individual mailbox could not be verified."
			case catch != nil && catch.Status == "reject":
				result.Informative = boolPtr(true)
				result.CatchAll = boolPtr(false)
				result.Note = "The server accepted the recipient and rejected a random address."
			default:
				result.Retryable = catch != nil && retryableSMTPStatus(catch.Status)
				result.Note = "The server accepted the recipient, but the catch-all check was inconclusive."
			}
			return result
		case "reject":
			rejects++
		case "blocked":
			blocked = &attempt
		default:
			result.Retryable = result.Retryable || retryableSMTPStatus(attempt.Status)
		}
	}
	switch {
	case rejects == len(routes.targets) && rejects > 0 && !routes.incomplete:
		result.Informative = boolPtr(true)
		result.Note = "All mail servers rejected the recipient."
	case blocked != nil:
		result.setReply(*blocked)
		result.Note = "The server blocked verification. Mailbox existence is unknown."
	case result.Retryable:
		result.RcptStatus = "tempfail"
		result.Note = "Verification timed out or a mail server was unavailable. Retry later or use a verification provider."
	default:
		result.RcptStatus = "unknown"
		result.Note = "No mail server gave a conclusive answer."
	}
	return result
}

func (r *SMTPProbe) setReply(attempt SMTPAttempt) {
	r.MX, r.Code, r.EnhancedCode, r.Response, r.RcptStatus = attempt.MX, attempt.Code, attempt.EnhancedCode, attempt.Response, attempt.Status
}

func probeSMTPHost(ctx context.Context, route mailRoute, email, control string) (SMTPAttempt, *SMTPAttempt) {
	return probeSMTPHostWithDial(ctx, route, email, control, func(ctx context.Context, address string, timeout time.Duration) (net.Conn, error) {
		return (&net.Dialer{Timeout: timeout}).DialContext(ctx, "tcp", address)
	})
}

func probeSMTPHostWithDial(ctx context.Context, route mailRoute, email, control string, dial smtpDialFunc) (SMTPAttempt, *SMTPAttempt) {
	result := SMTPAttempt{MX: route.host, Status: "unknown"}
	var conn net.Conn
	var err error
	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = time.Now().Add(5 * time.Second)
	}
	for i, ip := range route.ips {
		if ctx.Err() != nil {
			return smtpTransportFailure(result, ctx.Err()), nil
		}
		budget := time.Until(deadline)
		if i+1 < len(route.ips) {
			budget /= 2
		}
		if budget <= 0 {
			return smtpTransportFailure(result, context.DeadlineExceeded), nil
		}
		conn, err = dial(ctx, net.JoinHostPort(ip.String(), "25"), budget)
		if err == nil {
			break
		}
	}
	if err != nil {
		return smtpTransportFailure(result, err), nil
	}
	if conn == nil {
		return smtpTransportFailure(result, errors.New("no public address")), nil
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	if err := conn.SetDeadline(deadline); err != nil {
		return smtpTransportFailure(result, err), nil
	}
	client, err := smtp.NewClient(conn, route.host)
	if err != nil {
		return smtpTransportFailure(result, err), nil
	}
	helo := strings.TrimSpace(os.Getenv("EMAIL_CHECKER_SMTP_HELO"))
	if helo == "" {
		helo = "checker.apteva.local"
		if addr, ok := conn.LocalAddr().(*net.TCPAddr); ok && addr.IP.IsGlobalUnicast() && !addr.IP.IsPrivate() {
			if addr.IP.To4() != nil {
				helo = "[" + addr.IP.String() + "]"
			} else {
				helo = "[IPv6:" + addr.IP.String() + "]"
			}
		}
	}
	if err := client.Hello(helo); err != nil {
		return smtpTransportFailure(result, err), nil
	}
	if strings.IndexFunc(email, func(r rune) bool { return r > 127 }) >= 0 {
		if utf8, _ := client.Extension("SMTPUTF8"); !utf8 {
			result.Response = "Server does not advertise SMTPUTF8"
			return result, nil
		}
	}
	if err := client.Mail(strings.TrimSpace(os.Getenv("EMAIL_CHECKER_SMTP_FROM"))); err != nil {
		return smtpTransportFailure(result, err), nil
	}
	// Use the same connection and envelope so a load-balanced MX cannot
	// compare recipients on different servers. Never issue DATA.
	result = recipientReply(client, route.host, email)
	var catch *SMTPAttempt
	if result.Status == "ok" && control != "" && ctx.Err() == nil {
		reply := recipientReply(client, route.host, control)
		catch = &reply
	}
	_ = conn.SetDeadline(time.Now().Add(min(time.Until(deadline), 100*time.Millisecond)))
	_ = client.Quit()
	return result, catch
}

// net/smtp.Rcpt accepts every 25x reply and discards the code, including
// 252 ("cannot verify"). Keep the actual reply for both recipients.
func recipientReply(client *smtp.Client, host, email string) SMTPAttempt {
	result := SMTPAttempt{MX: host, Status: "unknown"}
	if strings.ContainsAny(email, "\r\n") {
		return result
	}
	id, err := client.Text.Cmd("RCPT TO:<%s>", email)
	if err != nil {
		return smtpTransportFailure(result, err)
	}
	client.Text.StartResponse(id)
	defer client.Text.EndResponse(id)
	code, message, err := client.Text.ReadResponse(0)
	if err != nil {
		return smtpTransportFailure(result, err)
	}
	result.Code, result.Response, result.EnhancedCode = code, message, parseEnhancedSMTPCode(message)
	if code == 250 || code == 251 {
		result.Status = "ok"
	} else {
		result.Status = classifyRecipientSMTPReply(code, result.EnhancedCode, message)
	}
	return result
}
