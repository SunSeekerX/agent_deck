package gateway

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"agent_deck/internal/core/config"
)

func TestStopCancelsRequestsAndWaitsForLogHook(t *testing.T) {
	t.Parallel()
	for _, stream := range []bool{false, true} {
		name := "json"
		if stream {
			name = "sse"
		}
		t.Run(name, func(t *testing.T) {
			entered := make(chan struct{})
			canceled := make(chan struct{})
			releaseUpstream := make(chan struct{})
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				if stream {
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = io.WriteString(w, "event: ping\ndata: {}\n\n")
					w.(http.Flusher).Flush()
				}
				close(entered)
				select {
				case <-r.Context().Done():
					close(canceled)
				case <-releaseUpstream:
				}
			}))
			defer upstream.Close()
			defer close(releaseUpstream)
			s := NewServer()
			cfg := appcfg.GatewayConfig{ListenAddr: "127.0.0.1:0", AgentModes: map[string]string{"claude": string(appcfg.RouteDirect)}, Upstreams: []appcfg.GatewayUpstream{{ID: "test", Name: "test", Protocol: appcfg.ProtocolAnthropicMessages, BaseURL: upstream.URL, APIKey: "test", Enabled: true}}}
			if err := s.Start(cfg); err != nil {
				t.Fatal(err)
			}
			defer func() {
				ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
				defer cancel()
				_ = s.Stop(ctx)
			}()
			logs := make(chan RequestLog, 1)
			releaseLog := make(chan struct{})
			var releaseOnce sync.Once
			defer releaseOnce.Do(func() { close(releaseLog) })
			s.SetLogHook(func(row RequestLog) { logs <- row; <-releaseLog })
			requestDone := make(chan struct{})
			go func() {
				defer close(requestDone)
				body := `{"model":"claude","max_tokens":16,"messages":[{"role":"user","content":"ping"}],"stream":` + nameBool(stream) + `}`
				client := &http.Client{Timeout: 5 * time.Second}
				resp, err := client.Post("http://"+s.Addr()+"/proxy/claude/v1/messages", "application/json", bytes.NewBufferString(body))
				if err == nil {
					_, _ = io.Copy(io.Discard, resp.Body)
					_ = resp.Body.Close()
				}
			}()
			select {
			case <-entered:
			case <-time.After(3 * time.Second):
				t.Fatal("upstream was not entered")
			}
			stopDone := make(chan error, 1)
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
				defer cancel()
				stopDone <- s.Stop(ctx)
			}()
			var row RequestLog
			select {
			case row = <-logs:
			case <-time.After(3 * time.Second):
				t.Fatal("missing cancellation log")
			}
			if row.StatusCode != http.StatusServiceUnavailable || !strings.Contains(row.ErrorMsg, "gateway shutdown") {
				t.Fatalf("cancellation log: %+v", row)
			}
			select {
			case err := <-stopDone:
				t.Fatalf("Stop returned before log hook finished: %v", err)
			case <-time.After(40 * time.Millisecond):
			}
			releaseOnce.Do(func() { close(releaseLog) })
			select {
			case err := <-stopDone:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("Stop did not finish")
			}
			select {
			case <-canceled:
			case <-time.After(3 * time.Second):
				t.Fatal("upstream was not canceled")
			}
			<-requestDone
			s.SetLogHook(nil)
			if err := s.Start(cfg); err != nil {
				t.Fatalf("restart after cancellation: %v", err)
			}
			response, err := http.Get("http://" + s.Addr() + "/health")
			if err != nil {
				t.Fatal(err)
			}
			response.Body.Close()
			if response.StatusCode != 200 {
				t.Fatalf("restarted gateway status %d", response.StatusCode)
			}
		})
	}
}

func nameBool(value bool) string {
	if value {
		return "true"
	}
	return "false"
}

func TestStopLogsCanceledRequestBodyRead(t *testing.T) {
	t.Parallel()
	s := NewServer()
	if err := s.Start(appcfg.GatewayConfig{ListenAddr: "127.0.0.1:0"}); err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = s.Stop(ctx)
	}()
	logs := make(chan RequestLog, 1)
	s.SetLogHook(func(row RequestLog) { logs <- row })
	reader, writer := io.Pipe()
	defer writer.Close()
	defer reader.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		client := &http.Client{Timeout: 5 * time.Second}
		resp, err := client.Post("http://"+s.Addr()+"/v1/messages", "application/json", reader)
		if err == nil {
			resp.Body.Close()
		}
	}()
	if _, err := writer.Write([]byte("{")); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for s.Stats().TotalRequests == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if s.Stats().TotalRequests == 0 {
		t.Fatal("request was not admitted")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := s.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case row := <-logs:
		if !strings.Contains(row.ErrorMsg, "gateway shutdown") {
			t.Fatalf("missing shutdown reason: %+v", row)
		}
	default:
		t.Fatal("body read cancellation was not logged")
	}
	writer.Close()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("client did not exit")
	}
}
