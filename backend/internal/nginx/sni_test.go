package nginx

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const sampleSNIMap = `# Public :443 — SNI split: Barn panel vs MTProto (mtg) camouflage.
# Panel SNI -> local panel TLS; everything else (Telegram fake-TLS) -> mtg.
map $ssl_preread_server_name $barn_sni_upstream {
    panel-skystark.eugen-bash.com 127.0.0.1:4443;
    default                       127.0.0.1:2443;
}

server {
    listen 443;
    listen [::]:443;
    proxy_pass $barn_sni_upstream;
    ssl_preread on;
}
`

func TestUpsertSNIMapAddsSiteBeforeDefault(t *testing.T) {
	got, err := upsertSNIMap(sampleSNIMap, []string{"ss.mylink.tech"}, "127.0.0.1:4443")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "ss.mylink.tech 127.0.0.1:4443;") {
		t.Fatalf("site SNI route missing:\n%s", got)
	}
	if !strings.Contains(got, "panel-skystark.eugen-bash.com 127.0.0.1:4443;") {
		t.Fatalf("panel SNI route lost:\n%s", got)
	}
	if !strings.Contains(got, "default                       127.0.0.1:2443;") {
		t.Fatalf("default mtg route lost:\n%s", got)
	}
	siteAt := strings.Index(got, "ss.mylink.tech")
	defaultAt := strings.Index(got, "default")
	if siteAt < 0 || defaultAt < 0 || siteAt > defaultAt {
		t.Fatalf("site route must appear before default:\n%s", got)
	}
}

func TestUpsertSNIMapUpdatesExistingSiteUpstream(t *testing.T) {
	withSite, err := upsertSNIMap(sampleSNIMap, []string{"ss.mylink.tech"}, "127.0.0.1:4443")
	if err != nil {
		t.Fatal(err)
	}
	got, err := upsertSNIMap(withSite, []string{"ss.mylink.tech"}, "127.0.0.1:4443")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(got, "ss.mylink.tech") != 1 {
		t.Fatalf("expected a single site route:\n%s", got)
	}
}

func TestUpsertSNIMapRejectsInvalidDomain(t *testing.T) {
	_, err := upsertSNIMap(sampleSNIMap, []string{"evil; return 200"}, "127.0.0.1:4443")
	if err == nil {
		t.Fatal("expected invalid domain to be rejected")
	}
}

func TestRemoveSNIMapDropsSiteButKeepsPanelAndDefault(t *testing.T) {
	withSite, err := upsertSNIMap(sampleSNIMap, []string{"ss.mylink.tech", "www.ss.mylink.tech"}, "127.0.0.1:4443")
	if err != nil {
		t.Fatal(err)
	}
	got := removeSNIMap(withSite, []string{"ss.mylink.tech", "www.ss.mylink.tech"})
	if strings.Contains(got, "ss.mylink.tech") {
		t.Fatalf("site routes still present:\n%s", got)
	}
	if !strings.Contains(got, "panel-skystark.eugen-bash.com 127.0.0.1:4443;") {
		t.Fatalf("panel SNI route lost:\n%s", got)
	}
	if !strings.Contains(got, "default                       127.0.0.1:2443;") {
		t.Fatalf("default mtg route lost:\n%s", got)
	}
}

func TestSiteSSLListenUsesPublic443WithoutMux(t *testing.T) {
	if got := siteSSLListen(false, "127.0.0.1:4443", "127.0.0.1:4443"); got != "443" {
		t.Fatalf("got %q, want 443", got)
	}
}

func TestSiteSSLListenPrefersPanelListenWhenMuxEnabled(t *testing.T) {
	if got := siteSSLListen(true, "127.0.0.1:4443", ""); got != "127.0.0.1:4443" {
		t.Fatalf("got %q, want panel listen", got)
	}
}

func TestSiteSSLListenPrefersExplicitPanelSSLListen(t *testing.T) {
	if got := siteSSLListen(true, "127.0.0.1:4443", "127.0.0.1:5443"); got != "127.0.0.1:5443" {
		t.Fatalf("got %q, want explicit PANEL_SSL_LISTEN", got)
	}
}

func TestSiteConfigTemplateUsesSSLListen(t *testing.T) {
	mgr, err := NewRealManager(RealConfig{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var buf strings.Builder
	err = mgr.configTmpl.Execute(&buf, map[string]any{
		"Primary":      "ss.mylink.tech",
		"Domains":      "ss.mylink.tech",
		"Upstream":     "http://127.0.0.1:18080",
		"SSL":          true,
		"ForceHTTPS":   true,
		"SSLListen":    "127.0.0.1:4443",
		"AcmeLocation": acmeChallengeLocation,
	})
	if err != nil {
		t.Fatal(err)
	}
	got := buf.String()
	if !strings.Contains(got, "listen 127.0.0.1:4443 ssl;") {
		t.Fatalf("expected internal SSL listen:\n%s", got)
	}
	if strings.Contains(got, "listen 443 ssl;") {
		t.Fatalf("public 443 listen must not be used behind SNI mux:\n%s", got)
	}
}

func TestRewriteSiteSSLListenMovesPublic443BehindMux(t *testing.T) {
	in := `server {
    listen 443 ssl;
    server_name ss.mylink.tech;
}
`
	got := rewriteSiteSSLListen(in, "127.0.0.1:4443")
	if !strings.Contains(got, "listen 127.0.0.1:4443 ssl;") {
		t.Fatalf("listen not rewritten:\n%s", got)
	}
	if strings.Contains(got, "listen 443 ssl;") {
		t.Fatalf("public listen still present:\n%s", got)
	}
}

func TestRepairSiteSNIRewritesVhostAndMap(t *testing.T) {
	root := t.TempDir()
	available := filepath.Join(root, "etc/nginx/sites-available")
	enabled := filepath.Join(root, "etc/nginx/sites-enabled")
	streamDir := filepath.Join(root, "etc/nginx/stream.d")
	for _, dir := range []string{available, enabled, streamDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(available, "barn-panel.conf"), []byte(`
server {
    listen 127.0.0.1:4443 ssl;
    server_name panel-skystark.eugen-bash.com;
}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	siteConf := `server {
    listen 80;
    server_name ss.mylink.tech;
}
server {
    listen 443 ssl;
    server_name ss.mylink.tech;
    ssl_certificate /etc/letsencrypt/live/ss.mylink.tech/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/ss.mylink.tech/privkey.pem;
}
`
	if err := os.WriteFile(filepath.Join(available, "barn-ss-mylink-tech.conf"), []byte(siteConf), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(streamDir, "sni-443.conf"), []byte(sampleSNIMap), 0o644); err != nil {
		t.Fatal(err)
	}

	mgr, err := NewRealManager(RealConfig{
		SitesAvailable: available,
		SitesEnabled:   enabled,
		HostRoot:       root,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.repairSiteSNILocked(); err != nil {
		t.Fatal(err)
	}

	gotSite, err := os.ReadFile(filepath.Join(available, "barn-ss-mylink-tech.conf"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(gotSite), "listen 127.0.0.1:4443 ssl;") {
		t.Fatalf("site listen not repaired:\n%s", gotSite)
	}
	gotMap, err := os.ReadFile(filepath.Join(streamDir, "sni-443.conf"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(gotMap), "ss.mylink.tech 127.0.0.1:4443;") {
		t.Fatalf("SNI map missing site route:\n%s", gotMap)
	}
	if !strings.Contains(string(gotMap), "default                       127.0.0.1:2443;") {
		t.Fatalf("default route lost:\n%s", gotMap)
	}
}
