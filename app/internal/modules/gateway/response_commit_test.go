package gateway

import (
	"agent_deck/internal/kit/applog"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

type committedHeaderPanicWriter struct {
	http.ResponseWriter
	panicked bool
}

func (w *committedHeaderPanicWriter) WriteHeader(code int) {
	w.ResponseWriter.WriteHeader(code)
	if !w.panicked {
		w.panicked = true
		w.ResponseWriter.(http.Flusher).Flush()
		panic("failed after committing headers")
	}
}
func TestCommittedHeaderPanicAbortsConnection(t *testing.T) {
	_, err := applog.Init(applog.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer applog.Close()
	s := NewServer()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.Handler().ServeHTTP(&committedHeaderPanicWriter{ResponseWriter: w}, r)
	}))
	defer srv.Close()
	res, err := http.Get(srv.URL + "/health")
	if err != nil {
		return
	}
	defer res.Body.Close()
	b, rerr := io.ReadAll(res.Body)
	if res.StatusCode == 200 && rerr == nil {
		t.Errorf("post-commit panic still produces successful HTTP 200 and clean EOF: %s", b)
	}
}
func TestFlushTracksCommit(t *testing.T) {
	rr := httptest.NewRecorder()
	w := &commitTrackingResponseWriter{ResponseWriter: rr}
	w.Flush()
	if !w.committed {
		t.Error("Flush committed HTTP 200 but wrapper considers response uncommitted")
	}
}
