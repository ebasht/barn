package nginx

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	defaultSNIMapPath     = "/etc/nginx/stream.d/sni-443.conf"
	defaultPanelSSLListen = "127.0.0.1:4443"
	publicSSLListen       = "443"
)

var (
	sniDomainPattern = regexp.MustCompile(`(?i)^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)+$`)
	sslListenPattern = regexp.MustCompile(`(?i)^(?:(?:\d{1,3}\.){3}\d{1,3}:\d{1,5}|\d{1,5}|\[[0-9a-f:]+\]:\d{1,5})$`)
	listenSSLLine    = regexp.MustCompile(`(?m)^(\s*)listen\s+[^;]+ssl;`)
)

func validSNIDomain(domain string) bool {
	domain = strings.TrimSpace(strings.ToLower(domain))
	return sniDomainPattern.MatchString(domain)
}

func validSSLListen(listen string) bool {
	listen = strings.TrimSpace(listen)
	if listen == publicSSLListen {
		return true
	}
	return sslListenPattern.MatchString(listen)
}

// siteSSLListen chooses the HTTPS bind address for site vhosts.
// Without an SNI mux, sites keep the public :443 listener.
func siteSSLListen(mux bool, panelListen, explicitListen string) string {
	if !mux {
		return publicSSLListen
	}
	if v := strings.TrimSpace(explicitListen); v != "" && validSSLListen(v) {
		return v
	}
	if v := strings.TrimSpace(panelListen); v != "" && validSSLListen(v) && v != publicSSLListen {
		return v
	}
	return defaultPanelSSLListen
}

func rewriteSiteSSLListen(content, listen string) string {
	listen = strings.TrimSpace(listen)
	if listen == "" {
		listen = publicSSLListen
	}
	return listenSSLLine.ReplaceAllString(content, "${1}listen "+listen+" ssl;")
}

func upsertSNIMap(content string, domains []string, upstream string) (string, error) {
	upstream = strings.TrimSpace(upstream)
	if !validSSLListen(upstream) {
		return "", fmt.Errorf("invalid SNI upstream %q", upstream)
	}
	clean := make([]string, 0, len(domains))
	for _, d := range uniqueDomains(domains) {
		d = strings.ToLower(d)
		if !validSNIDomain(d) {
			return "", fmt.Errorf("invalid SNI domain %q", d)
		}
		clean = append(clean, d)
	}
	if len(clean) == 0 {
		return content, nil
	}

	lines := strings.Split(content, "\n")
	start, end := sniMapBounds(lines)
	if start < 0 || end < 0 {
		return "", fmt.Errorf("SNI map block not found")
	}

	wanted := map[string]bool{}
	for _, d := range clean {
		wanted[d] = true
	}

	var body []string
	seen := map[string]bool{}
	defaultLine := ""
	for _, line := range lines[start+1 : end] {
		trim := strings.TrimSpace(line)
		if trim == "" || strings.HasPrefix(trim, "#") {
			body = append(body, line)
			continue
		}
		fields := strings.Fields(strings.TrimSuffix(trim, ";"))
		if len(fields) < 2 {
			body = append(body, line)
			continue
		}
		name := strings.ToLower(fields[0])
		if name == "default" {
			defaultLine = line
			continue
		}
		if wanted[name] {
			body = append(body, "    "+name+" "+upstream+";")
			seen[name] = true
			continue
		}
		body = append(body, line)
	}
	for _, d := range clean {
		if !seen[d] {
			body = append(body, "    "+d+" "+upstream+";")
		}
	}
	if defaultLine != "" {
		body = append(body, defaultLine)
	}

	out := append([]string{}, lines[:start+1]...)
	out = append(out, body...)
	out = append(out, lines[end:]...)
	return strings.Join(out, "\n"), nil
}

func removeSNIMap(content string, domains []string) string {
	drop := map[string]bool{}
	for _, d := range uniqueDomains(domains) {
		drop[strings.ToLower(d)] = true
	}
	if len(drop) == 0 {
		return content
	}
	lines := strings.Split(content, "\n")
	start, end := sniMapBounds(lines)
	if start < 0 || end < 0 {
		return content
	}
	out := append([]string{}, lines[:start+1]...)
	for _, line := range lines[start+1 : end] {
		trim := strings.TrimSpace(line)
		fields := strings.Fields(strings.TrimSuffix(trim, ";"))
		if len(fields) >= 1 && drop[strings.ToLower(fields[0])] && fields[0] != "default" {
			continue
		}
		out = append(out, line)
	}
	out = append(out, lines[end:]...)
	return strings.Join(out, "\n")
}

func sniMapBounds(lines []string) (start, end int) {
	start, end = -1, -1
	for i, line := range lines {
		trim := strings.TrimSpace(line)
		if start < 0 && strings.HasPrefix(trim, "map ") && strings.Contains(trim, "$ssl_preread_server_name") {
			start = i
			continue
		}
		if start >= 0 && trim == "}" {
			return start, i
		}
	}
	return -1, -1
}

func parseListenSSL(content string) string {
	for _, line := range strings.Split(content, "\n") {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "#") {
			continue
		}
		if !strings.HasPrefix(trim, "listen ") || !strings.Contains(trim, "ssl") {
			continue
		}
		rest := strings.TrimSuffix(strings.TrimSpace(strings.TrimPrefix(trim, "listen ")), ";")
		fields := strings.Fields(rest)
		if len(fields) == 0 {
			continue
		}
		return fields[0]
	}
	return ""
}

func serverNamesFromConfig(content string) []string {
	var names []string
	for _, line := range strings.Split(content, "\n") {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "#") || !strings.HasPrefix(trim, "server_name") {
			continue
		}
		rest := strings.TrimSuffix(strings.TrimSpace(strings.TrimPrefix(trim, "server_name")), ";")
		for _, part := range strings.Fields(rest) {
			if part != "_" {
				names = append(names, part)
			}
		}
	}
	return uniqueDomains(names)
}

func (m *RealManager) hostPath(abs string) string {
	return m.host.ChrootPath(abs)
}

func (m *RealManager) sniMapFile() string {
	preferred := m.hostPath(defaultSNIMapPath)
	if _, err := os.Stat(preferred); err == nil {
		return preferred
	}
	dir := m.hostPath("/etc/nginx/stream.d")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".conf") {
			continue
		}
		path := filepath.Join(dir, e.Name())
		b, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		if strings.Contains(string(b), "ssl_preread") && strings.Contains(string(b), "$ssl_preread_server_name") {
			return path
		}
	}
	return ""
}

func (m *RealManager) sniMuxEnabled() bool {
	return m.sniMapFile() != ""
}

func (m *RealManager) panelSSLListen() string {
	for _, name := range []string{
		"barn-panel.conf",
		"dockpilot-panel.conf",
		"dock-pilot-panel.conf",
	} {
		b, err := os.ReadFile(filepath.Join(m.available, name))
		if err != nil {
			continue
		}
		if listen := parseListenSSL(string(b)); listen != "" {
			return listen
		}
	}
	return ""
}

func (m *RealManager) resolvedSiteSSLListen() string {
	return siteSSLListen(m.sniMuxEnabled(), m.panelSSLListen(), m.panelSSLListenEnv)
}

func (m *RealManager) panelServerNames() []string {
	var names []string
	for _, name := range []string{
		"barn-panel.conf",
		"barn-panel-ip.conf",
		"dockpilot-panel.conf",
		"dockpilot-panel-ip.conf",
		"dock-pilot-panel.conf",
	} {
		b, err := os.ReadFile(filepath.Join(m.available, name))
		if err != nil {
			continue
		}
		names = append(names, serverNamesFromConfig(string(b))...)
	}
	return uniqueDomains(names)
}

func (m *RealManager) syncSNIMap(domains []string, remove bool) error {
	path := m.sniMapFile()
	if path == "" {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read SNI map: %w", err)
	}
	panel := map[string]bool{}
	for _, n := range m.panelServerNames() {
		panel[strings.ToLower(n)] = true
	}
	filtered := make([]string, 0, len(domains))
	for _, d := range uniqueDomains(domains) {
		if panel[strings.ToLower(d)] {
			continue
		}
		filtered = append(filtered, d)
	}
	var next string
	if remove {
		next = removeSNIMap(string(raw), filtered)
	} else {
		next, err = upsertSNIMap(string(raw), filtered, m.resolvedSiteSSLListen())
		if err != nil {
			return err
		}
	}
	if next == string(raw) {
		return nil
	}
	if err := m.host.WriteFile(path, []byte(next), 0o644); err != nil {
		return fmt.Errorf("write SNI map: %w", err)
	}
	m.logger.Info("nginx SNI map updated", "path", path, "remove", remove, "domains", filtered)
	return nil
}

func isPanelNginxFile(name string) bool {
	switch name {
	case "barn-panel.conf", "barn-panel-ip.conf",
		"dockpilot-panel.conf", "dockpilot-panel-ip.conf",
		"dock-pilot-panel.conf", "dock-pilot-panel-ip.conf",
		"default":
		return true
	}
	return strings.Contains(name, "panel")
}

func (m *RealManager) repairSiteSNILocked() error {
	if !m.sniMuxEnabled() {
		return nil
	}
	listen := m.resolvedSiteSSLListen()
	entries, err := os.ReadDir(m.available)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var domains []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasSuffix(name, ".conf") || isPanelNginxFile(name) {
			continue
		}
		if !strings.HasPrefix(name, "barn-") && !strings.HasPrefix(name, "dockpilot-") && !strings.HasPrefix(name, "dock-pilot-") {
			continue
		}
		path := filepath.Join(m.available, name)
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		content := string(raw)
		if !strings.Contains(content, "ssl_certificate") {
			continue
		}
		rewritten := rewriteSiteSSLListen(content, listen)
		if rewritten != content {
			if err := m.host.WriteFile(path, []byte(rewritten), 0o644); err != nil {
				return fmt.Errorf("rewrite site SSL listen %s: %w", name, err)
			}
			content = rewritten
		}
		domains = append(domains, serverNamesFromConfig(content)...)
	}
	if len(domains) == 0 {
		return nil
	}
	return m.syncSNIMap(domains, false)
}
