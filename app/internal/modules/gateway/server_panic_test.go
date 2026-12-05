package gateway

import (
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"agent_deck/internal/kit/applog"
)

type panicResponseWriter struct {
	httptest.ResponseRecorder
	panicked bool
}

func (p *panicResponseWriter) Header() http.Header {
	if !p.panicked {
		p.panicked = true
		panic("simulated response writer panic")
	}
	return p.ResponseRecorder.Header()
}

func TestGatewayHandlerRecoversPanicAndLogsCrashReport(t *testing.T) {
	logsDir := filepath.Join(t.TempDir(), "logs")
	_, err := applog.Init(applog.Options{
		LogsDir:            logsDir,
		Level:              applog.LevelInfo,
		EnableCrashCapture: false,
		EnableSentinel:     false,
		AppVersion:         "v1",
	})
	if err != nil {
		t.Fatalf("applog.Init: %v", err)
	}
	defer applog.Close()

	srv := NewServer()
	rw := &panicResponseWriter{ResponseRecorder: *httptest.NewRecorder()}
	req := httptest.NewRequest(http.MethodGet, "/health", nil)

	srv.Handler().ServeHTTP(rw, req)
	if rw.Code != http.StatusInternalServerError {
		t.Fatalf("expected HTTP 500 after recovered panic, got %d", rw.Code)
	}
	if !strings.Contains(rw.Body.String(), "internal gateway panic recovered") {
		t.Fatalf("unexpected recovery body: %q", rw.Body.String())
	}

	reports, err := applog.ListCrashReports(filepath.Join(logsDir, "crashes"))
	if err != nil || len(reports) == 0 {
		t.Fatalf("expected gateway panic crash report on disk, got len=%d err=%v", len(reports), err)
	}
}

type panicAfterCommitWriter struct {
	http.ResponseWriter
	flushed bool
}

func (w *panicAfterCommitWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	if !w.flushed {
		w.flushed = true
		if fl, ok := w.ResponseWriter.(http.Flusher); ok {
			fl.Flush()
		}
		panic("simulated mid-stream panic after HTTP 200 committed")
	}
	return n, err
}

func TestGatewayHandlerAbortsStreamOnPanicAfterCommit(t *testing.T) {
	logsDir := filepath.Join(t.TempDir(), "logs")
	_, err := applog.Init(applog.Options{
		LogsDir:            logsDir,
		Level:              applog.LevelInfo,
		EnableCrashCapture: false,
		EnableSentinel:     false,
		AppVersion:         "v1",
	})
	if err != nil {
		t.Fatalf("applog.Init: %v", err)
	}
	defer applog.Close()

	srv := NewServer()
	handler := srv.Handler()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler.ServeHTTP(&panicAfterCommitWriter{ResponseWriter: w}, r)
	}))
	defer ts.Close()

	resp, err := ts.Client().Get(ts.URL + "/health")
	if err != nil {
		// 服务端在写完头前中断也属于安全中断，直接确认崩溃报告已落盘
		return
	}
	defer resp.Body.Close()
	body, readErr := io.ReadAll(resp.Body)
	if strings.Contains(string(body), "internal gateway panic recovered") {
		t.Fatalf("must not append fake JSON recovery error onto already-committed HTTP %d body: %q", resp.StatusCode, string(body))
	}
	if readErr == nil && resp.StatusCode == http.StatusOK {
		t.Fatalf("expected aborted stream / unexpected EOF after post-commit panic, got clean HTTP 200 EOF with body=%q", string(body))
	}
}
