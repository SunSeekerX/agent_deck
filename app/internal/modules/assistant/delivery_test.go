package assistant

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"strings"
	"testing"
	"time"
)

func TestMailTransactionsAndRefusal(t *testing.T) {
	for _, code := range []int{250, 451, 554, 0} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			// No network, DNS, credentials or delivery. Simulate only the RFC 5321
			// envelope and body over an in-memory pipe after SMTP authentication.
			send, recv := net.Pipe()
			defer send.Close()
			defer recv.Close()
			if e := send.SetDeadline(time.Now().Add(5 * time.Second)); e != nil {
				t.Fatal(e)
			}
			if e := recv.SetDeadline(time.Now().Add(5 * time.Second)); e != nil {
				t.Fatal(e)
			}
			d := Delivery{Channel: SMTP, Server: "mail.example.org:587", Account: "from@example.org", Address: "to@example.org"}
			captured := make(chan string, 1)
			go func() {
				defer recv.Close()
				tp := textproto.NewReader(bufio.NewReader(recv))
				io.WriteString(recv, "220 mail.example.org\r\n")
				for {
					line, e := tp.ReadLine()
					if e != nil {
						return
					}
					switch {
					case strings.HasPrefix(line, "EHLO "):
						io.WriteString(recv, "250 mail.example.org\r\n")
					case strings.HasPrefix(line, "MAIL FROM:<from@example.org>"):
						io.WriteString(recv, "250 OK\r\n")
					case line == "RCPT TO:<to@example.org>":
						io.WriteString(recv, "250 OK\r\n")
					case line == "DATA":
						io.WriteString(recv, "354 data\r\n")
						raw, _ := tp.ReadDotBytes()
						captured <- string(raw)
						if code != 0 {
							fmt.Fprintf(recv, "%d status\r\n", code)
						}
						return
					default:
						io.WriteString(recv, "550 unexpected\r\n")
						return
					}
				}
			}()
			client, e := smtp.NewClient(send, "mail.example.org")
			if e != nil {
				t.Fatal(e)
			}
			e = submitMail(client, d, "run-1", "hello\nrésumé")
			if (e == nil) != (code == 250) || confirmedNoDelivery(e) != (code >= 400) {
				t.Fatalf("code=%d err=%v definitive=%v", code, e, confirmedNoDelivery(e))
			}
			if code != 250 && (!errors.Is(e, ErrSend) || failure(e) != string(ErrSend)) {
				t.Fatalf("wrong error class %v", e)
			}
			select {
			case raw := <-captured:
				msg, e := mail.ReadMessage(strings.NewReader(raw))
				if e != nil || msg.Header.Get("Message-ID") != "<run-1@agentdeck.local>" {
					t.Fatalf("receipt: %v", e)
				}
				data, err := io.ReadAll(base64.NewDecoder(base64.StdEncoding, msg.Body))
				if err != nil || string(data) != "hello\nrésumé" {
					t.Fatal("mail encoding")
				}
			case <-time.After(time.Second):
				t.Fatal("mail was not submitted")
			}
		})
	}
	if validRecipient("a@example.org\r\nBcc:b@example.org") {
		t.Error("newline accepted")
	}
	if _, _, e := smtpEndpoint("example.org:25"); e == nil {
		t.Fatal("cleartext SMTP accepted")
	}
	if post := sendMail(context.Background(), Delivery{}, "", ""); post == nil {
		t.Fatal("empty target accepted")
	}
}

func TestWebhookReceiptsAndDeliveryBounds(t *testing.T) {
	t.Parallel()
	robot := Delivery{Channel: Feishu, Address: "https://open.larksuite.com/open-apis/bot/v2/hook/robot-name"}
	for _, tc := range []struct {
		body     string
		accepted bool
		refused  bool
	}{
		{"{\"StatusCode\":0}", true, false},
		{"{\"code\":0,\"StatusCode\":0}", true, false},
		{"{\"code\":19024}", false, true},
		{"{\"code\":0,\"StatusCode\":1}", false, false},
		{"{\"errcode\":0}", false, false},
		{"not a receipt", false, false},
		{strings.Repeat(" ", 65537) + "{\"code\":0}", false, false},
	} {
		calls := 0
		client := publicClient()
		client.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
			calls++
			if r.GetBody != nil {
				t.Fatal("automatic replay allowed")
			}
			return reply(200, tc.body), nil
		})
		err := postWebhook(context.Background(), client, robot, "run_1", "sample", time.Now())
		if (err == nil) != tc.accepted || confirmedNoDelivery(err) != tc.refused || calls != 1 {
			t.Fatalf("accepted=%v refused=%v calls=%d error=%v", tc.accepted, tc.refused, calls, err)
		}
	}
	unused := publicClient()
	unused.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		t.Fatal("invalid destination reached transport")
		return nil, ErrSend
	})
	for _, d := range []Delivery{
		{Channel: WeCom, Address: "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=a&key=b"},
		{Channel: Feishu, Address: "https://open.feishu.cn/open-apis/bot/v2/hook/id/more"},
		{Channel: Feishu, Address: "https://open.feishu.cn/open-apis/bot/v2/hook/%2e%2e"},
		{Channel: DingTalk, Address: "https://oapi.dingtalk.com/robot/send"},
		{Channel: DingTalk, Address: "https://oapi.dingtalk.com/robot/send?access_token=%00#ignored"},
		{Channel: Webhook, Address: "http://example.org/task"},
		{Channel: Webhook, Address: "https://example.org/task#not-sent"},
	} {
		if err := postWebhook(context.Background(), unused, d, "a", "sample", time.Now()); !confirmedNoDelivery(err) || !errors.Is(err, ErrTarget) {
			t.Fatal("invalid target", d.Channel, err)
		}
	}
	wecom := Delivery{Channel: WeCom, Address: "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=a"}
	if err := postWebhook(context.Background(), unused, wecom, "a", strings.Repeat("中", 683), time.Now()); !confirmedNoDelivery(err) || !errors.Is(err, ErrLimit) {
		t.Fatal("oversized robot message", err)
	}
	if err := postWebhook(context.Background(), unused, robot, "a\r\nX-Header: other", "text", time.Now()); !confirmedNoDelivery(err) || !errors.Is(err, ErrInput) {
		t.Fatal("invalid id", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := postWebhook(ctx, unused, robot, "a", "hello", time.Now()); !confirmedNoDelivery(err) || !errors.Is(err, context.Canceled) {
		t.Fatal("canceled before transmission", err)
	}
}

func TestMailRefusesUnapprovedConnection(t *testing.T) {
	t.Parallel()
	for _, addr := range []string{"smtp.example.org:25", "127.0.0.1:465", "smtp.local:587", "smtp.example.org?token=x:587", "[::1]:587"} {
		if _, _, err := smtpEndpoint(addr); err == nil {
			t.Error(addr)
		}
	}
	valid := Delivery{Channel: SMTP, Server: "smtp.example.org:465", Account: "one@example.org", Address: "two@example.org"}
	if err := sendMail(context.Background(), valid, "run", "text"); !confirmedNoDelivery(err) || !errors.Is(err, ErrTarget) {
		t.Fatal(err)
	}
	valid.Password = "mock"
	if err := sendMail(context.Background(), valid, "run\r\nBcc: other", "text"); !confirmedNoDelivery(err) || !errors.Is(err, ErrInput) {
		t.Fatal(err)
	}
}

// Both ports use a private test certificate and an in-memory transport.
// Credentials are never sent until the authenticated TLS handshake succeeds.
func TestMailTLSAndSTARTTLS(t *testing.T) {
	t.Parallel()
	const host = "smtp.example.org"
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	x := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{host}, NotBefore: now.Add(-time.Minute), NotAfter: now.Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, x, x, pub, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	server := &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}, MinVersion: tls.VersionTLS12}
	for _, tc := range []struct {
		port   string
		refuse bool
	}{{"465", false}, {"587", false}, {"587", true}} {
		t.Run(fmt.Sprintf("%s_refuse_%v", tc.port, tc.refuse), func(t *testing.T) {
			send, recv := net.Pipe()
			defer send.Close()
			defer recv.Close()
			for _, conn := range []net.Conn{send, recv} {
				if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
					t.Fatal(err)
				}
			}
			done := make(chan error, 1)
			go func() {
				defer recv.Close()
				conn := recv
				if tc.port == "465" {
					conn = tls.Server(recv, server)
				}
				reader := textproto.NewReader(bufio.NewReader(conn))
				io.WriteString(conn, "220 smtp.example.org\r\n")
				greet := func() bool {
					line, err := reader.ReadLine()
					return err == nil && strings.HasPrefix(line, "EHLO ")
				}
				if !greet() {
					done <- errors.New("expected EHLO")
					return
				}
				if tc.port == "587" {
					io.WriteString(conn, "250-example.org\r\n250 STARTTLS\r\n")
					line, err := reader.ReadLine()
					if err != nil || line != "STARTTLS" {
						done <- errors.New("expected TLS before authentication")
						return
					}
					if tc.refuse {
						io.WriteString(conn, "454 TLS unavailable\r\n")
						if _, err = reader.ReadLine(); err == nil {
							done <- errors.New("continued without TLS")
							return
						}
						done <- nil
						return
					}
					io.WriteString(conn, "220 start\r\n")
					conn = tls.Server(recv, server)
					reader = textproto.NewReader(bufio.NewReader(conn))
					if !greet() {
						done <- errors.New("expected EHLO after STARTTLS")
						return
					}
				}
				io.WriteString(conn, "250-example.org\r\n250 AUTH PLAIN\r\n")
				line, err := reader.ReadLine()
				if err != nil || line != "AUTH PLAIN "+base64.StdEncoding.EncodeToString([]byte("\x00test@example.org\x00mock")) {
					done <- errors.New("unexpected AUTH")
					return
				}
				_, err = io.WriteString(conn, "235 accepted\r\n")
				done <- err
			}()
			d := Delivery{Account: "test@example.org", Password: "mock"}
			client, err := authenticateMail(send, tc.port, &tls.Config{ServerName: host, RootCAs: pool, MinVersion: tls.VersionTLS12}, d)
			send.Close()
			if e := <-done; e != nil {
				t.Fatal(e)
			}
			if tc.refuse {
				if client != nil || !confirmedNoDelivery(err) {
					t.Fatal("failed open", err)
				}
			} else if client == nil || err != nil {
				t.Fatal("TLS authentication failed", err)
			}
		})
	}
}
