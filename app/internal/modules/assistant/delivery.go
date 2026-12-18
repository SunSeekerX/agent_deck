package assistant

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/smtp"
	"net/textproto"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Only mark a failure as definitive before transmission or after an explicit
// refusal. A lost reply must stay ambiguous, including across restarts.
type deliveryRejection struct{ error }

func (e deliveryRejection) Unwrap() error { return e.error }

func noDelivery(err error) error { return deliveryRejection{err} }
func confirmedNoDelivery(err error) bool {
	var refusal deliveryRejection
	return errors.As(err, &refusal)
}

// Never follow redirects carrying user data. Resolve once, check each
// address and dial that literal address to prevent DNS rebinding.
func publicClient() *http.Client {
	return &http.Client{
		Transport: &http.Transport{DialContext: publicDial, MaxResponseHeaderBytes: 64 << 10,
			TLSHandshakeTimeout: 12 * time.Second, ResponseHeaderTimeout: 30 * time.Second, IdleConnTimeout: 30 * time.Second},
		Timeout: 45 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// Reject private, test, transition and reserved destinations before dialing.
var nonPublicPrefixes = [...]netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("3fff::/20"),
}

func publicIP(a netip.Addr) bool {
	if a.Zone() != "" {
		return false
	}
	a = a.Unmap()
	if !a.IsValid() || !a.IsGlobalUnicast() || a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast() {
		return false
	}
	if a.Is6() && a.As16()[0]&0xe0 != 0x20 { // global unicast assignment 2000::/3
		return false
	}
	for _, prefix := range nonPublicPrefixes {
		if prefix.Contains(a) {
			return false
		}
	}
	return true
}
func publicDial(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, ErrTarget
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil || len(ips) == 0 {
		return nil, ErrTarget
	}
	d := net.Dialer{Timeout: 10 * time.Second}
	for _, ip := range ips {
		if !publicIP(ip) {
			continue
		}
		if c, e := d.DialContext(ctx, network, net.JoinHostPort(ip.String(), port)); e == nil {
			return c, nil
		}
	}
	return nil, ErrTarget
}
func publicURL(raw string) (*url.URL, error) {
	if len(raw) > 8192 || !utf8.ValidString(raw) || strings.ContainsAny(raw, "\\\r\n\t") {
		return nil, ErrTarget
	}
	u, e := url.Parse(raw)
	if e != nil || u.Hostname() == "" || u.User != nil || u.Opaque != "" || strings.HasSuffix(u.Host, ":") {
		return nil, ErrTarget
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return nil, ErrTarget
	}
	if port := u.Port(); port != "" {
		if n, e := strconv.ParseUint(port, 10, 16); e != nil || n == 0 {
			return nil, ErrTarget
		}
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.Contains(host, "%") || strings.Contains(host, "..") || strings.HasSuffix(host, ".") {
		return nil, ErrTarget
	}
	if ip, e := netip.ParseAddr(host); e == nil {
		if !publicIP(ip) {
			return nil, ErrTarget
		}
	} else if !strings.Contains(host, ".") {
		return nil, ErrTarget
	}
	return u, nil
}

func (d Delivery) allows(u *url.URL) bool {
	if u == nil || u.Scheme != "https" || u.User != nil || u.Fragment != "" {
		return false
	}
	host := strings.ToLower(u.Host)
	token := func(name string) bool {
		values, err := url.ParseQuery(u.RawQuery)
		return err == nil && len(values[name]) == 1 && strings.TrimSpace(values.Get(name)) != ""
	}
	switch d.Channel {
	case WeCom:
		return host == "qyapi.weixin.qq.com" && u.EscapedPath() == "/cgi-bin/webhook/send" && token("key")
	case Feishu:
		id, ok := strings.CutPrefix(u.EscapedPath(), "/open-apis/bot/v2/hook/")
		return (host == "open.feishu.cn" || host == "open.larksuite.com") && ok && id != "" && !strings.ContainsAny(id, "/%.")
	case DingTalk:
		return host == "oapi.dingtalk.com" && u.EscapedPath() == "/robot/send" && token("access_token")
	case Webhook:
		return true
	}
	return false
}
func mac(key, message string) string {
	h := hmac.New(sha256.New, []byte(key))
	h.Write([]byte(message))
	return base64.StdEncoding.EncodeToString(h.Sum(nil))
}

func checkMessage(id, text string) error {
	if id == "" || len(id) > 128 || text == "" || !utf8.ValidString(text) {
		return ErrInput
	}
	if len(text) > maxResult {
		return ErrLimit
	}
	// A run ID also appears in the MIME Message-ID or the HTTP header.
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return ErrInput
		}
	}
	return nil
}

func postWebhook(ctx context.Context, client *http.Client, d Delivery, id, text string, at time.Time) error {
	if err := checkMessage(id, text); err != nil {
		return noDelivery(err)
	}
	u, e := publicURL(d.Address)
	if e != nil || !d.allows(u) {
		return noDelivery(ErrTarget)
	}
	content := map[string]string{"content": text}
	var body map[string]any
	switch d.Channel {
	case Webhook:
		body = map[string]any{"id": id, "text": text}
	case Feishu:
		body = map[string]any{"msg_type": "text", "content": map[string]string{"text": text}}
		if d.Secret != "" {
			ts := strconv.FormatInt(at.Unix(), 10)
			body["timestamp"] = ts
			body["sign"] = mac(ts+"\n"+d.Secret, "")
		}
	case WeCom, DingTalk:
		if d.Channel == WeCom && len(text) > 2048 {
			return noDelivery(ErrLimit)
		}
		body = map[string]any{"msgtype": "text", "text": content}
		if d.Channel == DingTalk && d.Secret != "" {
			ts := strconv.FormatInt(at.UnixMilli(), 10)
			params := u.Query()
			params.Set("timestamp", ts)
			params.Set("sign", mac(d.Secret, ts+"\n"+d.Secret))
			u.RawQuery = params.Encode()
		}
	default:
		return noDelivery(ErrTarget)
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return noDelivery(ErrSend)
	}
	req, e := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(raw))
	if e != nil {
		return noDelivery(ErrTarget)
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("Idempotency-Key", id)
	req.GetBody = nil // No implicit retries for a bot that does not honor this key.
	if err := ctx.Err(); err != nil {
		return noDelivery(err)
	}
	resp, e := client.Do(req)
	if e != nil {
		if errors.Is(e, ErrTarget) {
			return noDelivery(ErrTarget)
		}
		return ErrSend
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ErrSend
	}
	if d.Channel == Webhook {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 65537))
	if err != nil || len(data) > 65536 {
		return ErrSend
	}
	var ack struct {
		Code       *int
		ErrCode    *int
		StatusCode *int
	}
	if json.Unmarshal(data, &ack) != nil {
		return ErrSend
	}
	code := ack.ErrCode
	if d.Channel == Feishu {
		code = ack.Code
		if code != nil && ack.StatusCode != nil && *code != *ack.StatusCode {
			return ErrSend
		}
		if code == nil {
			code = ack.StatusCode
		}
	}
	if code == nil {
		return ErrSend
	}
	if *code != 0 {
		return noDelivery(ErrSend)
	}
	return nil
}

func smtpEndpoint(addr string) (string, string, error) {
	host, port, e := net.SplitHostPort(addr)
	if e != nil || host == "" || strings.ContainsAny(host, " /\\\r\n@?#%") || (port != "465" && port != "587") {
		return "", "", ErrTarget
	}
	if u, err := publicURL("https://" + addr); err != nil || u.Host != addr {
		return "", "", ErrTarget
	}
	return host, port, nil
}
func sendMail(ctx context.Context, d Delivery, id, text string) error {
	if err := checkMessage(id, text); err != nil {
		return noDelivery(err)
	}
	host, port, e := smtpEndpoint(d.Server)
	if e != nil || len(d.Address) > 320 || len(d.Account) > 320 || !validRecipient(d.Address) || !validRecipient(d.Account) || d.Password == "" || strings.IndexByte(d.Password, 0) >= 0 {
		return noDelivery(ErrTarget)
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	conn, err := publicDial(ctx, "tcp", d.Server)
	if err != nil {
		return noDelivery(ErrSend)
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	if conn.SetDeadline(deadline) != nil {
		return noDelivery(ErrSend)
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	opts := &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
	client, err := authenticateMail(conn, port, opts, d)
	if err != nil {
		return err
	}
	defer client.Close()
	return submitMail(client, d, id, text)
}

func authenticateMail(conn net.Conn, port string, opts *tls.Config, d Delivery) (*smtp.Client, error) {
	if port != "465" && port != "587" {
		return nil, noDelivery(ErrTarget)
	}
	var secure net.Conn = conn
	if port == "465" {
		secure = tls.Client(conn, opts)
	}
	client, e := smtp.NewClient(secure, opts.ServerName)
	if e != nil {
		return nil, noDelivery(ErrSend)
	}
	if port == "587" && client.StartTLS(opts) != nil {
		_ = client.Close()
		return nil, noDelivery(ErrSend)
	}
	if client.Auth(smtp.PlainAuth("", d.Account, d.Password, opts.ServerName)) != nil {
		_ = client.Close()
		return nil, noDelivery(ErrSend)
	}
	return client, nil
}

func submitMail(c *smtp.Client, d Delivery, id, text string) error {
	if c.Mail(d.Account) != nil || c.Rcpt(d.Address) != nil {
		return noDelivery(ErrSend)
	}
	w, err := c.Data()
	if err != nil {
		return noDelivery(ErrSend)
	}
	header := fmt.Sprintf("From: %s\r\nTo: %s\r\nDate: %s\r\nSubject: AgentDeck\r\nMessage-ID: <%s@agentdeck.local>\r\n", d.Account, d.Address, time.Now().Format(time.RFC1123Z), id)
	if _, err = io.WriteString(w, header); err != nil || writeMailBody(w, text) != nil {
		return ErrSend
	}
	if err = w.Close(); err != nil {
		var status *textproto.Error
		if errors.As(err, &status) && status.Code >= 400 && status.Code < 600 {
			return noDelivery(ErrSend)
		}
		return ErrSend
	}
	// The DATA reply is the acceptance receipt. A lost QUIT reply must not
	// cause an accepted message to be sent again.
	_ = c.Quit()
	return nil
}
