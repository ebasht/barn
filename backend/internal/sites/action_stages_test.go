package sites

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/ebash/barn/backend/internal/db"
	"github.com/ebash/barn/backend/internal/nginx"
	"github.com/ebash/barn/backend/internal/ssl"
)

func TestNilReporterDoesNotPanic(t *testing.T) {
	ctx := WithStageReporter(context.Background(), nil)
	BeginStage(ctx, StageStarting)
	FinishStage(ctx, StageStarting)
	FailStage(ctx, StageStarting, errors.New("ignored"))

	err := runActionStages(ctx, []actionStage{
		{name: StageStopping, run: func(context.Context) error { return nil }},
		{name: StageChecking, run: func(context.Context) error { return errors.New("check failed") }},
	})
	if err == nil || err.Error() != "check failed" {
		t.Fatalf("err = %v", err)
	}
}

func TestContainerStageNames(t *testing.T) {
	if got, want := containerStageNames("start"), []string{StageStarting, StageChecking}; !slices.Equal(got, want) {
		t.Fatalf("start = %v, want %v", got, want)
	}
	if got, want := containerStageNames("stop"), []string{StageStopping, StageChecking}; !slices.Equal(got, want) {
		t.Fatalf("stop = %v, want %v", got, want)
	}
	if got, want := containerStageNames("restart"), []string{StageStopping, StageStarting, StageChecking}; !slices.Equal(got, want) {
		t.Fatalf("restart = %v, want %v", got, want)
	}
}

func TestDeleteStageNames(t *testing.T) {
	bot := deleteStageNames(db.Site{
		SiteType:   "telegram_bot",
		PrimaryUrl: "telegram://dock-bot",
	})
	if got, want := bot, []string{StageStopping, StageDeleting}; !slices.Equal(got, want) {
		t.Fatalf("bot = %v, want %v", got, want)
	}

	web := deleteStageNames(db.Site{
		SiteType:   "web",
		PrimaryUrl: "https://example.com",
	})
	if got, want := web, []string{StageStopping, StageRemovingProxy, StageRemovingCertificate, StageDeleting}; !slices.Equal(got, want) {
		t.Fatalf("web = %v, want %v", got, want)
	}

	noHost := deleteStageNames(db.Site{
		SiteType:   "web",
		PrimaryUrl: "",
	})
	if got, want := noHost, []string{StageStopping, StageRemovingProxy, StageDeleting}; !slices.Equal(got, want) {
		t.Fatalf("web without primary url = %v, want %v", got, want)
	}
	if slices.Contains(noHost, StageRemovingCertificate) {
		t.Fatalf("web without primary url includes %s: %v", StageRemovingCertificate, noHost)
	}
}

func TestRunActionStagesSuccess(t *testing.T) {
	ctx, got := recordStages()
	names := containerStageNames("start")
	var ran []string
	if err := runActionStages(ctx, stageRuns(names, &ran, -1, nil)); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(ran, names) {
		t.Fatalf("ran = %v, want %v", ran, names)
	}
	requireEvents(t, *got, []StageEvent{
		{Stage: StageStarting, Phase: StageStart},
		{Stage: StageStarting, Phase: StageDone},
		{Stage: StageChecking, Phase: StageStart},
		{Stage: StageChecking, Phase: StageDone},
	})
}

func TestRunActionStagesFirstStageError(t *testing.T) {
	ctx, got := recordStages()
	names := containerStageNames("restart")
	stageErr := errors.New("stop failed")
	var ran []string
	err := runActionStages(ctx, stageRuns(names, &ran, 0, stageErr))
	if !errors.Is(err, stageErr) {
		t.Fatalf("err = %v", err)
	}
	if !slices.Equal(ran, []string{StageStopping}) {
		t.Fatalf("ran = %v", ran)
	}
	requireEvents(t, *got, []StageEvent{
		{Stage: StageStopping, Phase: StageStart},
		{Stage: StageStopping, Phase: StageError, Error: stageErr.Error()},
	})
}

func TestRunActionStagesLaterStageError(t *testing.T) {
	ctx, got := recordStages()
	names := containerStageNames("restart")
	stageErr := errors.New("start failed")
	var ran []string
	err := runActionStages(ctx, stageRuns(names, &ran, 1, stageErr))
	if !errors.Is(err, stageErr) {
		t.Fatalf("err = %v", err)
	}
	if !slices.Equal(ran, []string{StageStopping, StageStarting}) {
		t.Fatalf("ran = %v", ran)
	}
	requireEvents(t, *got, []StageEvent{
		{Stage: StageStopping, Phase: StageStart},
		{Stage: StageStopping, Phase: StageDone},
		{Stage: StageStarting, Phase: StageStart},
		{Stage: StageStarting, Phase: StageError, Error: stageErr.Error()},
	})
}

func TestRunActionStagesThreeStageOrder(t *testing.T) {
	ctx, got := recordStages()
	names := containerStageNames("restart")
	var ran []string
	if err := runActionStages(ctx, stageRuns(names, &ran, -1, nil)); err != nil {
		t.Fatal(err)
	}
	wantRan := []string{StageStopping, StageStarting, StageChecking}
	if !slices.Equal(ran, wantRan) {
		t.Fatalf("ran = %v, want %v", ran, wantRan)
	}
	requireEvents(t, *got, []StageEvent{
		{Stage: StageStopping, Phase: StageStart},
		{Stage: StageStopping, Phase: StageDone},
		{Stage: StageStarting, Phase: StageStart},
		{Stage: StageStarting, Phase: StageDone},
		{Stage: StageChecking, Phase: StageStart},
		{Stage: StageChecking, Phase: StageDone},
	})
}

func TestDeleteWarningStagesFinish(t *testing.T) {
	siteID := uuid.New()
	site := db.Site{Slug: "demo", PrimaryUrl: "https://example.com/docs", SiteType: "web"}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	t.Run("nil nginx and ssl", func(t *testing.T) {
		svc := &Service{logger: logger}
		ctx, got := recordStages()
		err := runActionStages(ctx, []actionStage{
			{name: StageRemovingProxy, run: svc.removeProxyForDelete(siteID, site)},
			{name: StageRemovingCertificate, run: svc.removeCertificateForDelete(siteID, site)},
		})
		if err != nil {
			t.Fatal(err)
		}
		requireEvents(t, *got, []StageEvent{
			{Stage: StageRemovingProxy, Phase: StageStart},
			{Stage: StageRemovingProxy, Phase: StageDone},
			{Stage: StageRemovingCertificate, Phase: StageStart},
			{Stage: StageRemovingCertificate, Phase: StageDone},
		})
	})

	t.Run("nginx remove error skips test and reload", func(t *testing.T) {
		proxy := &fakeNginx{removeErr: errors.New("remove failed")}
		svc := &Service{logger: logger, nginx: proxy}
		ctx, got := recordStages()
		err := runActionStages(ctx, []actionStage{
			{name: StageRemovingProxy, run: svc.removeProxyForDelete(siteID, site)},
		})
		if err != nil {
			t.Fatal(err)
		}
		if proxy.removeCalls != 1 || proxy.testCalls != 0 || proxy.reloadCalls != 0 {
			t.Fatalf("nginx calls remove=%d test=%d reload=%d", proxy.removeCalls, proxy.testCalls, proxy.reloadCalls)
		}
		if proxy.configKey != "example.com" {
			t.Fatalf("config key = %q", proxy.configKey)
		}
		requireEvents(t, *got, []StageEvent{
			{Stage: StageRemovingProxy, Phase: StageStart},
			{Stage: StageRemovingProxy, Phase: StageDone},
		})
	})

	t.Run("empty primary url uses slug", func(t *testing.T) {
		proxy := &fakeNginx{}
		noHost := db.Site{Slug: "demo", SiteType: "web"}
		svc := &Service{logger: logger, nginx: proxy}
		if err := svc.removeProxyForDelete(siteID, noHost)(context.Background()); err != nil {
			t.Fatal(err)
		}
		if proxy.configKey != "demo" {
			t.Fatalf("config key = %q", proxy.configKey)
		}
	})

	t.Run("certificate error finishes", func(t *testing.T) {
		certs := &fakeCertificates{deleteErr: errors.New("cert failed")}
		svc := &Service{logger: logger, ssl: certs}
		ctx, got := recordStages()
		err := runActionStages(ctx, []actionStage{
			{name: StageRemovingCertificate, run: svc.removeCertificateForDelete(siteID, site)},
		})
		if err != nil {
			t.Fatal(err)
		}
		if certs.calls != 1 || certs.domain != "example.com" {
			t.Fatalf("certificate calls=%d domain=%q", certs.calls, certs.domain)
		}
		requireEvents(t, *got, []StageEvent{
			{Stage: StageRemovingCertificate, Phase: StageStart},
			{Stage: StageRemovingCertificate, Phase: StageDone},
		})
	})
}

type fakeNginx struct {
	removeErr   error
	configKey   string
	removeCalls int
	testCalls   int
	reloadCalls int
}

func (f *fakeNginx) WriteConfig(context.Context, string, nginx.SiteConfig) error { return nil }

func (f *fakeNginx) RemoveConfig(_ context.Context, siteKey string) error {
	f.removeCalls++
	f.configKey = siteKey
	return f.removeErr
}

func (f *fakeNginx) TestConfig(context.Context) error {
	f.testCalls++
	return nil
}

func (f *fakeNginx) Reload(context.Context) error {
	f.reloadCalls++
	return nil
}

func (f *fakeNginx) EnsureHostDefaults(context.Context) error { return nil }

type fakeCertificates struct {
	deleteErr error
	domain    string
	calls     int
}

func (f *fakeCertificates) IssueCertificate(context.Context, []string) error { return nil }

func (f *fakeCertificates) DeleteCertificate(_ context.Context, primaryDomain string) error {
	f.calls++
	f.domain = primaryDomain
	return f.deleteErr
}

var (
	_ nginx.Manager = (*fakeNginx)(nil)
	_ ssl.Manager   = (*fakeCertificates)(nil)
)

func recordStages() (context.Context, *[]StageEvent) {
	events := make([]StageEvent, 0)
	ctx := WithStageReporter(context.Background(), func(event StageEvent) {
		events = append(events, event)
	})
	return ctx, &events
}

// stageRuns builds stages in names order. failAt, when >= 0, makes that stage return failErr.
func stageRuns(names []string, ran *[]string, failAt int, failErr error) []actionStage {
	stages := make([]actionStage, 0, len(names))
	for i, name := range names {
		stageName := name
		index := i
		stages = append(stages, actionStage{
			name: stageName,
			run: func(context.Context) error {
				*ran = append(*ran, stageName)
				if index == failAt {
					return failErr
				}
				return nil
			},
		})
	}
	return stages
}

func requireEvents(t *testing.T, got, want []StageEvent) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("events = %#v, want %#v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("event %d = %#v, want %#v", i, got[i], want[i])
		}
	}
}
