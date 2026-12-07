package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	sitesvc "github.com/ebash/barn/backend/internal/sites"
)

// wantsEventStream reports whether the client asked for stage events on this request.
// Streaming is opt-in: query stream=1 or an Accept value containing text/event-stream.
func wantsEventStream(r *http.Request) bool {
	if r == nil {
		return false
	}
	if r.URL != nil && r.URL.Query().Get("stream") == "1" {
		return true
	}
	return strings.Contains(r.Header.Get("Accept"), "text/event-stream")
}

// writeSSE writes one SSE frame and flushes it. data is compact JSON.
func writeSSE(w http.ResponseWriter, event string, data any) {
	payload, err := json.Marshal(data)
	if err != nil {
		payload = []byte("null")
	}
	_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, payload)
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
}

type streamDone struct {
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
}

// actionStream is a response already switched to text/event-stream.
// After openActionStream succeeds, callers must not write a JSON status line.
type actionStream struct {
	w         http.ResponseWriter
	sawError  bool
	openStage string
}

// openActionStream commits to SSE when the client asked for it and the writer
// can flush. A missing flusher leaves the JSON path untouched.
func openActionStream(w http.ResponseWriter, r *http.Request) (*actionStream, bool) {
	if !wantsEventStream(r) {
		return nil, false
	}
	if _, ok := w.(http.Flusher); !ok {
		return nil, false
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	return &actionStream{w: w}, true
}

func (s *actionStream) report(ev sitesvc.StageEvent) {
	if s.sawError {
		return
	}
	switch ev.Phase {
	case sitesvc.StageStart:
		s.openStage = ev.Stage
	case sitesvc.StageDone, sitesvc.StageError:
		if ev.Stage == s.openStage {
			s.openStage = ""
		}
		if ev.Phase == sitesvc.StageError {
			s.sawError = true
		}
	}
	writeSSE(s.w, "stage", ev)
}

func (s *actionStream) withContext(ctx context.Context) context.Context {
	return sitesvc.WithStageReporter(ctx, s.report)
}

func (s *actionStream) succeed(result any) {
	writeSSE(s.w, "result", result)
	writeSSE(s.w, "done", streamDone{Status: "succeeded"})
}

// fail ends the stream. When the service returned without phase error, one
// stage error is emitted for the stage still in progress so later stages are
// not reported done. There is no result event.
func (s *actionStream) fail(err error, fallbackStage string) {
	if err == nil {
		return
	}
	if !s.sawError {
		stage := s.openStage
		if stage == "" {
			stage = fallbackStage
		}
		s.report(sitesvc.StageEvent{
			Stage: stage,
			Phase: sitesvc.StageError,
			Error: err.Error(),
		})
	}
	writeSSE(s.w, "done", streamDone{Status: "failed", Error: err.Error()})
}

// runStage emits one handler-owned stage around synchronous work.
// BeginStage runs before work so the client sees the stage while the call blocks.
func runStage[T any](s *actionStream, ctx context.Context, stage string, work func(context.Context) (T, error)) {
	ctx = s.withContext(ctx)
	sitesvc.BeginStage(ctx, stage)
	result, err := work(ctx)
	if err != nil {
		sitesvc.FailStage(ctx, stage, err)
		s.fail(err, stage)
		return
	}
	sitesvc.FinishStage(ctx, stage)
	s.succeed(result)
}
