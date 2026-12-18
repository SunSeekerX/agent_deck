package assistant

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func reply(code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Content-Type": []string{"text/html; charset=utf-8"}}}
}

func TestPublicOnlyAndNoRedirect(t *testing.T) {
	for _, ip := range []string{"127.0.0.1", "10.0.0.5", "192.168.1.2", "::1", "fd00::2", "::ffff:127.0.0.1", "0.0.0.0", "172.16.2.3", "169.254.169.254", "100.100.100.200", "0.1.2.3", "248.0.0.1", "64:ff9b:1::1", "3fff::1", "2002::42"} {
		if publicIP(netip.MustParseAddr(ip)) {
			t.Error(ip)
		}
	}
	for _, u := range []string{"https://localhost:90/", "file:///a.txt", "https://u:p@example.org", "https://192.168.0.3/", "https://[::1]/", "javascript:alert(0)", "https://example.org:70000", "https://example.org:0", "https://example.org.."} {
		if _, e := publicURL(u); e == nil {
			t.Error(u)
		}
	}
	calls := 0
	c := publicClient()
	c.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		v := reply(307, "")
		v.Header.Set("Location", "https://other.example.org/")
		return v, nil
	})
	if e := postWebhook(context.Background(), c, Delivery{Channel: Webhook, Address: "https://example.org/send"}, "a", "text", time.Now()); e == nil || calls != 1 {
		t.Fatal("redirect followed")
	}
}

func TestWebhookContracts(t *testing.T) {
	tests := []struct {
		ch                 Channel
		endpoint, response string
	}{
		{WeCom, "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=sample", `{"errcode":0}`},
		{DingTalk, "https://oapi.dingtalk.com/robot/send?access_token=test", `{"errcode":0}`},
		{Feishu, "https://open.feishu.cn/open-apis/bot/v2/hook/id", `{"code":0}`},
		{Webhook, "https://events.example.org/tasks", ""},
	}
	at := time.Unix(1700000000, 0)
	for _, test := range tests {
		t.Run(string(test.ch), func(t *testing.T) {
			d := Delivery{Channel: test.ch, Address: test.endpoint, Secret: "sample"}
			c := publicClient()
			c.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
				var data map[string]any
				if e := json.NewDecoder(r.Body).Decode(&data); e != nil {
					t.Fatal(e)
				}
				if r.Method != "POST" || r.Header.Get("Idempotency-Key") != "run1" {
					t.Error("request")
				}
				switch test.ch {
				case Feishu:
					sign := hmac.New(sha256.New, []byte("1700000000\nsample"))
					if data["timestamp"] != "1700000000" || data["sign"] != base64.StdEncoding.EncodeToString(sign.Sum(nil)) || data["msg_type"] != "text" || data["content"].(map[string]any)["text"] != "hello" {
						t.Error(data)
					}
				case DingTalk:
					sign := hmac.New(sha256.New, []byte("sample"))
					sign.Write([]byte("1700000000000\nsample"))
					if r.URL.Query().Get("sign") != base64.StdEncoding.EncodeToString(sign.Sum(nil)) {
						t.Error("bad DingTalk signature")
					}
					fallthrough
				case WeCom:
					if data["msgtype"] != "text" || data["text"].(map[string]any)["content"] != "hello" {
						t.Error(data)
					}
				case Webhook:
					if data["text"] != "hello" || data["id"] != "run1" {
						t.Error(data)
					}
				}
				return reply(200, test.response), nil
			})
			if e := postWebhook(context.Background(), c, d, "run1", "hello", at); e != nil {
				t.Fatal(e)
			}
			if test.ch != Webhook {
				c.Transport = roundTrip(func(r *http.Request) (*http.Response, error) { return reply(200, `{"errcode":1,"code":42}`), nil })
				if postWebhook(context.Background(), c, d, "r", "hi", at) == nil {
					t.Fatal("ignored bot error")
				}
			}
		})
	}
}

func TestBrowserInteraction(t *testing.T) {
	if browserPath() == "" {
		t.Skip("browser not installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	deliveries := 0
	action := "/save"
	label := "Message"
	cl := publicClient()
	cl.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.Method == "POST" {
			deliveries++
			b, _ := io.ReadAll(r.Body)
			v, _ := url.ParseQuery(string(b))
			if r.URL.Path != "/save" || v.Get("message") != "  reviewed\nkey=part of message  " || len(v) != 1 || r.GetBody != nil {
				t.Errorf("unexpected form %v", v)
			}
			return reply(200, "OK"), nil
		}
		switch r.URL.Path {
		case "/first":
			return reply(200, `<html><base href="/nested/"><a hidden href="/no">Next</a><a style="display:none" href="/no">Next</a><a href="../second"><b>Next</b></a></html>`), nil
		case "/second":
			return reply(200, `<script>not text</script><h2>Second</h2><p>Content</p>`), nil
		case "/form":
			return reply(200, fmt.Sprintf(`<p>Form</p><form method="post" action="%s"><label>%s<textarea required name="message"></textarea></label><input type="hidden" name="role" value="extra"></form>`, action, label)), nil
		case "/without_text":
			return reply(200, `<form method="post" action="/save"><textarea required name="message" aria-label="Feedback"></textarea></form>`), nil
		}
		return reply(404, "missing"), nil
	})
	got, e := visit(ctx, cl, Web{URL: "https://docs.example.org/first", Link: "Next"}, "", false)
	if e != nil || got.Text != "Second\nContent" {
		t.Fatalf("link: %+v %v", got, e)
	}
	w := Web{URL: "https://docs.example.org/form", Fields: "message=  {{result}}  "}
	p, e := visit(ctx, cl, w, "", false)
	if e != nil || p.Action != "https://docs.example.org/save" || deliveries != 0 {
		t.Fatalf("preview: %+v %v", p, e)
	}
	_, e = visit(ctx, cl, w, "reviewed\r\nkey=part of message", true, p.Action, p.FormHash)
	if e != nil || deliveries != 1 {
		t.Fatalf("form: %v %d", e, deliveries)
	}
	action = "/changed"
	_, e = visit(ctx, cl, w, "reviewed", true, p.Action, p.FormHash)
	if !confirmedNoDelivery(e) || !errors.Is(e, ErrTarget) || deliveries != 1 {
		t.Fatal("submitted changed form")
	}
	action = "/save"
	label = "Different purpose"
	_, e = visit(ctx, cl, w, "reviewed", true, p.Action, p.FormHash)
	if !confirmedNoDelivery(e) || !errors.Is(e, ErrTarget) || deliveries != 1 {
		t.Fatal("submitted form after field purpose changed")
	}
	label = "Message"
	w.Fields = "message=new template"
	_, e = visit(ctx, cl, w, "reviewed", true, p.Action, p.FormHash)
	if !confirmedNoDelivery(e) || !errors.Is(e, ErrTarget) || deliveries != 1 {
		t.Fatal("submitted changed field mapping")
	}
	w.URL = "https://docs.example.org/without_text"
	got, e = visit(ctx, cl, w, "", false)
	if e != nil || got.Action != "https://docs.example.org/save" || got.Text != "" || deliveries != 1 {
		t.Fatalf("empty form preview: %+v %v", got, e)
	}
}

func TestTrackPageAndSkipUnchanged(t *testing.T) {
	rt, n := testRuntime(t)
	pageText := "city"
	rt.browser = func(context.Context, Web, string, bool, ...string) (page, error) {
		return page{Text: pageText, Origin: "site.example.org"}, nil
	}
	task := Task{Request: Request{Instruction: "check", Engine: "writer", Web: Web{URL: "https://site.example.org"}}}
	task.begin("first", time.Time{}, time.Now())
	step := func(Phase, string) error { return nil }
	for i := 0; i < 3; i++ {
		if i == 2 {
			pageText = "different"
		}
		if err := rt.prepare(context.Background(), &task, step); err != nil {
			t.Fatal(err)
		}
		if task.Current.Unchanged != (i == 1) {
			t.Fatal("wrong comparison")
		}
		task.Current.Phase = Done
		task.begin("next", time.Now(), time.Now())
	}
	if n.Load() != 2 {
		t.Fatal("unnecessary call")
	}
}

func TestFormPreviewBoundaries(t *testing.T) {
	t.Parallel()
	w := Web{Fields: " message =  {{result}}  \r\nname=Alex=Lee\r\n"}
	answer := "a\r\nb=case"
	p, e := w.FormPreview(answer)
	if e != nil || p != "message=  a\n  b=case  \nname=Alex=Lee" {
		t.Fatalf("preview: %q %v", p, e)
	}
	v, e := w.formValues(answer, nil)
	if e != nil || len(v) != 2 || v["message"] != "  a\nb=case  " || v["name"] != "Alex=Lee" {
		t.Fatal(v, e)
	}
	for _, field := range []string{"a=x\na=y", "a", "=value", "a=\x00", "{{result}}=value"} {
		if _, e := (Web{Fields: field}).FormPreview("text"); !errors.Is(e, ErrInput) {
			t.Errorf("field %q accepted", field)
		}
	}
	w.Fields = "message=" + strings.Repeat("{{result}}", 1000)
	if _, e := w.FormPreview(strings.Repeat("x", maxResult)); !errors.Is(e, ErrLimit) {
		t.Fatal("unbounded expansion")
	}
}

func TestWebReadAndOriginBoundaries(t *testing.T) {
	t.Parallel()
	if text, err := pageText("<main>Visible</main><p aria-hidden=True>hidden</p><p inert>hidden</p><span style='display: none !important'>hidden</span>"); err != nil || text != "Visible" {
		t.Fatal(text, err)
	}
	u, _ := publicURL("https://site.example.org/home")
	for _, tc := range [][2]string{
		{"https://other.example.org/", "next"},
		{"", "http://site.example.org/"},
		{"", "//other.example.org"},
		{"", "https://x@site.example.org/"},
		{"", "/\\other"},
	} {
		if _, err := pageURL(u, tc[0], tc[1]); !errors.Is(err, ErrTarget) {
			t.Errorf("accepted %q", tc)
		}
	}
	if target, err := pageURL(u, "/ok/", "page"); err != nil || target.String() != "https://site.example.org/ok/page" {
		t.Fatal(target, err)
	}
	for _, media := range []string{"text/html-mismatch", "application/octet-stream", "text/plain; charset=utf-8"} {
		client := publicClient()
		client.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
			r := reply(200, "<sample>text</sample>")
			r.Header.Set("Content-Type", media)
			return r, nil
		})
		p, e := visit(context.Background(), client, Web{URL: u.String()}, "", false)
		if strings.HasPrefix(media, "text/plain") {
			if e != nil || p.Text != "<sample>text</sample>" {
				t.Fatal(p, e)
			}
		} else if !errors.Is(e, ErrWeb) {
			t.Fatal(media, e)
		}
	}
	unused := publicClient()
	unused.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
		t.Fatal("query made before checking approval")
		return nil, ErrWeb
	})
	for _, w := range []Web{
		{URL: "http://site.example.org/", Fields: "name=one"},
		{URL: u.String(), Fields: "name=one", Link: "next"},
		{URL: u.String()},
	} {
		if _, e := visit(context.Background(), unused, w, "result", true, "target", "hash"); !confirmedNoDelivery(e) {
			t.Fatal("ambiguous before request", e)
		}
	}
}

func TestPageRedirectsStayWithinReadScope(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		redirect string
		requests int
	}{
		{"/new/page", 2},
		{"https://other.example.org/", 1},
		{"http://site.example.org/", 1},
		{"/loop", 5},
	} {
		count := 0
		c := publicClient()
		c.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
			count++
			if req.Method != http.MethodGet || req.Header.Get("Referer") != "" || req.URL.Host != "site.example.org" {
				t.Fatal("forwarded data outside origin")
			}
			if req.URL.Path == "/new/page" {
				return reply(200, "<p>Next</p>"), nil
			}
			v := reply(302, "")
			v.Header.Set("Location", tc.redirect)
			return v, nil
		})
		p, err := visit(context.Background(), c, Web{URL: "https://site.example.org/start?private=1"}, "", false)
		if count != tc.requests {
			t.Fatalf("requests %d expected %d", count, tc.requests)
		}
		if tc.requests == 2 {
			if err != nil || p.Origin != "site.example.org/new/page" || p.Text != "Next" {
				t.Fatal(p, err)
			}
		} else if !errors.Is(err, ErrWeb) {
			t.Fatal("unexpected redirect", p, err)
		}
	}
}
