package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	sitesvc "github.com/ebash/barn/backend/internal/sites"
)

func TestWantsEventStream(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		target string
		accept string
		want   bool
	}{
		{name: "stream=1", target: "/api/sites?stream=1", want: true},
		{name: "stream=1 with other query", target: "/api/sites?x=1&stream=1", want: true},
		{name: "accept event stream", target: "/api/sites", accept: "text/event-stream", want: true},
		{name: "accept contains event stream", target: "/api/sites", accept: "application/json, text/event-stream;q=0.9", want: true},
		{name: "stream=1 and json accept", target: "/api/sites?stream=1", accept: "application/json", want: true},
		{name: "stream=0 with event stream accept", target: "/api/sites?stream=0", accept: "text/event-stream", want: true},
		{name: "no signal", target: "/api/sites", want: false},
		{name: "stream=0", target: "/api/sites?stream=0", want: false},
		{name: "stream=true", target: "/api/sites?stream=true", want: false},
		{name: "json accept", target: "/api/sites", accept: "application/json", want: false},
		{name: "empty accept", target: "/api/sites", accept: "", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequest(http.MethodPost, tt.target, nil)
			if tt.accept != "" {
				req.Header.Set("Accept", tt.accept)
			}
			if got := wantsEventStream(req); got != tt.want {
				t.Fatalf("wantsEventStream() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestWriteSSEActionStream(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		event string
		data  any
		want  string
	}{
		{
			name:  "start",
			event: "stage",
			data:  sitesvc.StageEvent{Stage: sitesvc.StageStopping, Phase: sitesvc.StageStart},
			want:  "event: stage\ndata: {\"stage\":\"stopping\",\"phase\":\"start\"}\n\n",
		},
		{
			name:  "done",
			event: "stage",
			data:  sitesvc.StageEvent{Stage: sitesvc.StageStopping, Phase: sitesvc.StageDone},
			want:  "event: stage\ndata: {\"stage\":\"stopping\",\"phase\":\"done\"}\n\n",
		},
		{
			name:  "error",
			event: "stage",
			data:  sitesvc.StageEvent{Stage: sitesvc.StageStarting, Phase: sitesvc.StageError, Error: "boom"},
			want:  "event: stage\ndata: {\"stage\":\"starting\",\"phase\":\"error\",\"error\":\"boom\"}\n\n",
		},
		{
			name:  "result",
			event: "result",
			data:  map[string]string{"action": "stop"},
			want:  "event: result\ndata: {\"action\":\"stop\"}\n\n",
		},
		{
			name:  "done succeeded",
			event: "done",
			data:  streamDone{Status: "succeeded"},
			want:  "event: done\ndata: {\"status\":\"succeeded\"}\n\n",
		},
		{
			name:  "done failed",
			event: "done",
			data:  streamDone{Status: "failed", Error: "disk full"},
			want:  "event: done\ndata: {\"status\":\"failed\",\"error\":\"disk full\"}\n\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			rec := httptest.NewRecorder()
			writeSSE(rec, tt.event, tt.data)
			if rec.Body.String() != tt.want {
				t.Fatalf("body\n got %q\nwant %q", rec.Body.String(), tt.want)
			}
			if !rec.Flushed {
				t.Fatal("expected the frame to be flushed")
			}
		})
	}
}

func TestActionStreamHeadersAndFlusherFallback(t *testing.T) {
	t.Parallel()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/sites/x/export", nil)
	req.Header.Set("Accept", "text/event-stream")
	stream, ok := openActionStream(rec, req)
	if !ok || stream == nil {
		t.Fatal("expected SSE")
	}
	if rec.Body.Len() != 0 {
		t.Fatalf("opening the stream wrote a body: %q", rec.Body.String())
	}
	headers := map[string]string{
		"Content-Type":      "text/event-stream",
		"Cache-Control":     "no-cache",
		"Connection":        "keep-alive",
		"X-Accel-Buffering": "no",
	}
	for key, want := range headers {
		if got := rec.Header().Get(key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}

	plain := httptest.NewRequest(http.MethodPost, "/api/sites", nil)
	if _, ok := openActionStream(httptest.NewRecorder(), plain); ok {
		t.Fatal("JSON request was switched to SSE")
	}

	bare := &flushlessResponseWriter{header: make(http.Header)}
	streamReq := httptest.NewRequest(http.MethodPost, "/api/sites?stream=1", nil)
	if got, ok := openActionStream(bare, streamReq); ok || got != nil {
		t.Fatal("missing http.Flusher should stay on the JSON path")
	}
	if got := bare.Header().Get("Content-Type"); got != "" {
		t.Fatalf("Content-Type = %q, want no SSE headers", got)
	}
}

func TestActionStreamSingleStageSuccess(t *testing.T) {
	t.Parallel()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/sites?stream=1", nil)
	stream, ok := openActionStream(rec, req)
	if !ok {
		t.Fatal("expected SSE")
	}
	runStage(stream, req.Context(), sitesvc.StageCreating, func(context.Context) (map[string]string, error) {
		return map[string]string{"id": "site-1"}, nil
	})

	want := "" +
		"event: stage\ndata: {\"stage\":\"creating\",\"phase\":\"start\"}\n\n" +
		"event: stage\ndata: {\"stage\":\"creating\",\"phase\":\"done\"}\n\n" +
		"event: result\ndata: {\"id\":\"site-1\"}\n\n" +
		"event: done\ndata: {\"status\":\"succeeded\"}\n\n"
	if rec.Body.String() != want {
		t.Fatalf("body\n got %q\nwant %q", rec.Body.String(), want)
	}
	if !rec.Flushed {
		t.Fatal("expected frames to be flushed")
	}
}

func TestActionStreamSingleStageFailure(t *testing.T) {
	t.Parallel()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/sites?stream=1", nil)
	stream, ok := openActionStream(rec, req)
	if !ok {
		t.Fatal("expected SSE")
	}
	runStage(stream, req.Context(), sitesvc.StageSaving, func(context.Context) (struct{}, error) {
		return struct{}{}, errors.New("slug taken")
	})

	want := "" +
		"event: stage\ndata: {\"stage\":\"saving\",\"phase\":\"start\"}\n\n" +
		"event: stage\ndata: {\"stage\":\"saving\",\"phase\":\"error\",\"error\":\"slug taken\"}\n\n" +
		"event: done\ndata: {\"status\":\"failed\",\"error\":\"slug taken\"}\n\n"
	if rec.Body.String() != want {
		t.Fatalf("body\n got %q\nwant %q", rec.Body.String(), want)
	}
	if strings.Contains(rec.Body.String(), "event: result") {
		t.Fatalf("failure wrote a result event:\n%s", rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), `"phase":"done"`) {
		t.Fatalf("failed stage was marked done:\n%s", rec.Body.String())
	}
}

func TestActionStreamServiceErrorIsNotDuplicated(t *testing.T) {
	t.Parallel()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/sites/x/container/restart?stream=1", nil)
	stream, ok := openActionStream(rec, req)
	if !ok {
		t.Fatal("expected SSE")
	}
	ctx := stream.withContext(req.Context())
	sitesvc.BeginStage(ctx, sitesvc.StageStopping)
	sitesvc.FinishStage(ctx, sitesvc.StageStopping)
	sitesvc.BeginStage(ctx, sitesvc.StageStarting)
	sitesvc.FailStage(ctx, sitesvc.StageStarting, errors.New("start container"))
	sitesvc.BeginStage(ctx, sitesvc.StageChecking)
	sitesvc.FinishStage(ctx, sitesvc.StageChecking)
	stream.fail(errors.New("start container"), sitesvc.StageStopping)

	body := rec.Body.String()
	if strings.Count(body, `"phase":"error"`) != 1 {
		t.Fatalf("stage error count = %d\n%s", strings.Count(body, `"phase":"error"`), body)
	}
	if strings.Contains(body, sitesvc.StageChecking) {
		t.Fatalf("later stage was reported after failure:\n%s", body)
	}
	if strings.Contains(body, "event: result") {
		t.Fatalf("failure wrote a result event:\n%s", body)
	}
	if !strings.Contains(body, "event: done\ndata: {\"status\":\"failed\",\"error\":\"start container\"}\n\n") {
		t.Fatalf("missing done failed:\n%s", body)
	}
}

func TestActionStreamSynthesizesStageError(t *testing.T) {
	t.Parallel()

	t.Run("open stage", func(t *testing.T) {
		t.Parallel()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/?stream=1", nil)
		stream, ok := openActionStream(rec, req)
		if !ok {
			t.Fatal("expected SSE")
		}
		ctx := stream.withContext(req.Context())
		sitesvc.BeginStage(ctx, sitesvc.StageStarting)
		stream.fail(errors.New("inspect failed"), sitesvc.StageStopping)

		want := "" +
			"event: stage\ndata: {\"stage\":\"starting\",\"phase\":\"start\"}\n\n" +
			"event: stage\ndata: {\"stage\":\"starting\",\"phase\":\"error\",\"error\":\"inspect failed\"}\n\n" +
			"event: done\ndata: {\"status\":\"failed\",\"error\":\"inspect failed\"}\n\n"
		if rec.Body.String() != want {
			t.Fatalf("body\n got %q\nwant %q", rec.Body.String(), want)
		}
	})

	t.Run("fallback before any stage", func(t *testing.T) {
		t.Parallel()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodDelete, "/?stream=1", nil)
		stream, ok := openActionStream(rec, req)
		if !ok {
			t.Fatal("expected SSE")
		}
		stream.fail(errors.New("not found"), sitesvc.StageStopping)

		want := "" +
			"event: stage\ndata: {\"stage\":\"stopping\",\"phase\":\"error\",\"error\":\"not found\"}\n\n" +
			"event: done\ndata: {\"status\":\"failed\",\"error\":\"not found\"}\n\n"
		if rec.Body.String() != want {
			t.Fatalf("body\n got %q\nwant %q", rec.Body.String(), want)
		}
	})
}

type flushlessResponseWriter struct {
	header http.Header
	body   strings.Builder
	status int
}

func (w *flushlessResponseWriter) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}

func (w *flushlessResponseWriter) Write(p []byte) (int, error) {
	return w.body.WriteString(string(p))
}

func (w *flushlessResponseWriter) WriteHeader(status int) {
	w.status = status
}
