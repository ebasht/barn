package deployments

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/ebash/barn/backend/internal/db"
	"github.com/ebash/barn/backend/internal/sites"
)

func TestPlannedStageIDs(t *testing.T) {
	cases := []struct {
		name string
		site db.Site
		want []string
	}{
		{
			name: "bot",
			site: db.Site{SiteType: sites.SiteTypeTelegramBot, NginxSslEnabled: true},
			want: []string{"cloning", "building", "starting", "cleaning"},
		},
		{
			name: "web+port",
			site: db.Site{SiteType: sites.SiteTypeWeb},
			want: []string{
				"cloning", "building", "allocating_port", "starting",
				"writing_nginx", "testing_nginx", "reloading_nginx", "cleaning",
			},
		},
		{
			name: "web+host",
			site: db.Site{SiteType: sites.SiteTypeWeb, DockerNetworkHost: true},
			want: []string{
				"cloning", "building", "host_network", "starting",
				"writing_nginx", "testing_nginx", "reloading_nginx", "cleaning",
			},
		},
		{
			name: "web+ssl",
			site: db.Site{SiteType: sites.SiteTypeWeb, NginxSslEnabled: true},
			want: []string{
				"cloning", "building", "allocating_port", "starting",
				"writing_nginx", "testing_nginx", "reloading_nginx",
				"issuing_ssl", "updating_nginx_https", "testing_nginx_https", "reloading_nginx_https",
				"cleaning",
			},
		},
		{
			name: "web without ssl",
			site: db.Site{SiteType: sites.SiteTypeWeb, NginxSslEnabled: false},
			want: []string{
				"cloning", "building", "allocating_port", "starting",
				"writing_nginx", "testing_nginx", "reloading_nginx", "cleaning",
			},
		},
		{
			name: "web+host+ssl",
			site: db.Site{SiteType: sites.SiteTypeWeb, DockerNetworkHost: true, NginxSslEnabled: true},
			want: []string{
				"cloning", "building", "host_network", "starting",
				"writing_nginx", "testing_nginx", "reloading_nginx",
				"issuing_ssl", "updating_nginx_https", "testing_nginx_https", "reloading_nginx_https",
				"cleaning",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			steps := (&Worker{}).buildSteps(tc.site, uuid.Nil, "")
			gotSteps := make([]string, len(steps))
			for i, step := range steps {
				gotSteps[i] = step.id
			}
			if !slices.Equal(gotSteps, tc.want[:len(tc.want)-1]) {
				t.Fatalf("buildSteps = %v, want %v", gotSteps, tc.want[:len(tc.want)-1])
			}
			if got := plannedStageIDs(tc.site); !slices.Equal(got, tc.want) {
				t.Fatalf("plannedStageIDs = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestSSLStageIDsAbsentWhenDisabled(t *testing.T) {
	forbidden := []string{
		"issuing_ssl", "updating_nginx_https", "testing_nginx_https", "reloading_nginx_https",
	}
	sitesUnderTest := []db.Site{
		{SiteType: sites.SiteTypeTelegramBot},
		{SiteType: sites.SiteTypeWeb},
		{SiteType: sites.SiteTypeWeb, DockerNetworkHost: true},
		{SiteType: sites.SiteTypeWeb, NginxSslEnabled: false},
	}
	for _, site := range sitesUnderTest {
		if site.NginxSslEnabled {
			t.Fatal("fixture enables ssl")
		}
		for _, id := range plannedStageIDs(site) {
			if slices.Contains(forbidden, id) {
				t.Fatalf("site type %q host=%v includes %s", site.SiteType, site.DockerNetworkHost, id)
			}
		}
	}
}

func TestStepLogMessage(t *testing.T) {
	got := stepLogMessage("cloning", "Cloning repo")
	if got != "step:cloning Cloning repo" {
		t.Fatalf("got %q", got)
	}
}

func TestRunStepsStopsOnFailure(t *testing.T) {
	var started []string
	var called []string
	boom := errors.New("second step failed")
	steps := []deployStep{
		{
			id: "cloning",
			fn: func(context.Context) (db.Site, error) {
				called = append(called, "cloning")
				return db.Site{Slug: "cloned"}, nil
			},
		},
		{
			id: "building",
			fn: func(context.Context) (db.Site, error) {
				called = append(called, "building")
				return db.Site{}, boom
			},
		},
		{
			id: "starting",
			fn: func(context.Context) (db.Site, error) {
				called = append(called, "starting")
				return db.Site{}, nil
			},
		},
	}

	_, err := runSteps(context.Background(), db.Site{}, steps, func(step deployStep) {
		started = append(started, step.id)
	})
	if !errors.Is(err, boom) {
		t.Fatalf("error = %v", err)
	}
	if !slices.Equal(started, []string{"cloning", "building"}) {
		t.Fatalf("started = %v", started)
	}
	if !slices.Equal(called, []string{"cloning", "building"}) {
		t.Fatalf("called = %v", called)
	}
}
