package marketing

import (
	"bufio"
	"net"
	"strings"
	"testing"
	"time"
)

// A server that accepts and never answers must not hold a send forever:
// lead capture starts one send per submission.
func TestSMTPMailer_TimesOutOnSilentServer(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			defer c.Close() // hold the connection open, say nothing
		}
	}()
	host, port, _ := net.SplitHostPort(ln.Addr().String())
	m := &SMTPMailer{Host: host, Port: port, User: "u", Password: "p", From: "from@example.com", Timeout: 200 * time.Millisecond}

	done := make(chan error, 1)
	go func() { done <- m.Send("to@example.com", "s", "b", nil, nil) }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("send to a silent server succeeded")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("send still blocked after 3s; no timeout")
	}
}

func TestSMTPMailer_DefaultTimeout(t *testing.T) {
	if (&SMTPMailer{}).timeout() != smtpTimeout || smtpTimeout <= 0 {
		t.Errorf("default timeout = %v", (&SMTPMailer{}).timeout())
	}
}

// fakeSMTP speaks just enough SMTP (EHLO with AUTH, AUTH, MAIL, RCPT, DATA,
// QUIT) and returns the DATA it received.
func fakeSMTP(t *testing.T) (host, port string, got <-chan string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	out := make(chan string, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		r := bufio.NewReader(c)
		say := func(s string) { c.Write([]byte(s + "\r\n")) }
		say("220 fake")
		var data strings.Builder
		inData := false
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			if inData {
				if line == ".\r\n" {
					inData = false
					out <- data.String()
					say("250 ok")
					continue
				}
				data.WriteString(line)
				continue
			}
			switch cmd := strings.ToUpper(strings.Fields(line)[0]); cmd {
			case "EHLO":
				say("250-fake")
				say("250 AUTH PLAIN")
			case "AUTH":
				say("235 ok")
			case "DATA":
				inData = true
				say("354 go")
			case "QUIT":
				say("221 bye")
				return
			default:
				say("250 ok")
			}
		}
	}()
	h, p, _ := net.SplitHostPort(ln.Addr().String())
	return h, p, out
}

func TestSMTPMailer_SendsThroughServer(t *testing.T) {
	host, port, got := fakeSMTP(t)
	m := &SMTPMailer{Host: host, Port: port, User: "u", Password: "p", From: "from@example.com", Timeout: 2 * time.Second}
	if err := m.Send("to@example.com", "Hello", "<p>body</p>", nil, nil); err != nil {
		t.Fatalf("send: %v", err)
	}
	select {
	case data := <-got:
		if !strings.Contains(data, "Subject: Hello") || !strings.Contains(data, "<p>body</p>") {
			t.Errorf("server got %q", data)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("server received no DATA")
	}
}
