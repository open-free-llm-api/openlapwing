package config

import (
	"errors"
	"flag"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const systemProxyCacheTTL = 5 * time.Second

type systemProxyConfig struct {
	HTTPProxy  *url.URL
	HTTPSProxy *url.URL
	SOCKSProxy *url.URL
	Bypass     []string
}

var (
	sysProxyMu      sync.Mutex
	sysProxyCached  systemProxyConfig
	sysProxyAt      time.Time
	sysProxyNowFn   = time.Now
	sysProxyFetchFn = fetchOSSystemProxy
)

func isRunningUnderGoTest() bool {
	return flag.Lookup("test.v") != nil
}

func getCachedSystemProxy() systemProxyConfig {
	sysProxyMu.Lock()
	overridden := sysProxyFetchOverridden
	nowFn := sysProxyNowFn
	fetchFn := sysProxyFetchFn
	// Keep unit tests strictly isolated from the developer's real OS proxy settings
	// unless a test explicitly installs a stub via sysProxyFetchFn.
	if isRunningUnderGoTest() && !overridden {
		sysProxyMu.Unlock()
		return systemProxyConfig{}
	}
	now := nowFn()
	if !sysProxyAt.IsZero() && now.Sub(sysProxyAt) < systemProxyCacheTTL {
		cached := sysProxyCached
		sysProxyMu.Unlock()
		return cached
	}
	sysProxyMu.Unlock()

	fresh := fetchFn()

	sysProxyMu.Lock()
	sysProxyCached = fresh
	sysProxyAt = nowFn()
	sysProxyMu.Unlock()
	return fresh
}

var sysProxyFetchOverridden bool

func getEnvCaseInsensitive(upper string) string {
	if v := strings.TrimSpace(os.Getenv(upper)); v != "" {
		return v
	}
	return strings.TrimSpace(os.Getenv(strings.ToLower(upper)))
}

func envProxyForRequest(req *http.Request) (proxy *url.URL, bypassed bool) {
	if req == nil || req.URL == nil {
		return nil, false
	}
	noProxy := getEnvCaseInsensitive("NO_PROXY")
	if noProxy != "" {
		rules := strings.Split(noProxy, ",")
		if matchProxyBypass(req.URL.Hostname(), rules, true) {
			return nil, true
		}
	}
	scheme := strings.ToLower(strings.TrimSpace(req.URL.Scheme))
	var raw string
	if scheme == "https" {
		raw = getEnvCaseInsensitive("HTTPS_PROXY")
	}
	if raw == "" && scheme == "http" {
		raw = getEnvCaseInsensitive("HTTP_PROXY")
	}
	if raw == "" {
		raw = getEnvCaseInsensitive("ALL_PROXY")
	}
	if raw == "" {
		return nil, false
	}
	return buildProxyURL("http", raw, ""), false
}

// AutoProxyFunc resolves the outbound proxy when no explicit proxy_url is set:
// 1. Always bypasses loopback/local targets (localhost, 127.0.0.1, ::1, *.local).
// 2. Respects standard environment variables (HTTPS_PROXY, HTTP_PROXY, ALL_PROXY, NO_PROXY).
// 3. Falls back to the OS System Proxy (macOS SystemConfiguration / Windows Internet Settings / Linux GNOME gsettings & KDE kioslaverc).
// 4. Connects directly when neither environment nor OS proxy is configured.
func AutoProxyFunc(req *http.Request) (*url.URL, error) {
	if req == nil || req.URL == nil {
		return nil, nil
	}
	if isLoopbackOrLocalHost(req.URL.Hostname()) {
		return nil, nil
	}
	if envProxy, bypassed := envProxyForRequest(req); bypassed {
		return nil, nil
	} else if envProxy != nil {
		return envProxy, nil
	}
	sys := getCachedSystemProxy()
	return sys.proxyForRequest(req), nil
}

func (s systemProxyConfig) proxyForRequest(req *http.Request) *url.URL {
	if req == nil || req.URL == nil {
		return nil
	}
	host := strings.ToLower(strings.TrimSpace(req.URL.Hostname()))
	if host == "" || isLoopbackOrLocalHost(host) {
		return nil
	}
	if matchProxyBypass(host, s.Bypass, false) {
		return nil
	}
	scheme := strings.ToLower(strings.TrimSpace(req.URL.Scheme))
	switch scheme {
	case "https":
		if s.HTTPSProxy != nil {
			return s.HTTPSProxy
		}
		if s.HTTPProxy != nil {
			return s.HTTPProxy
		}
		return s.SOCKSProxy
	default:
		if s.HTTPProxy != nil {
			return s.HTTPProxy
		}
		if s.HTTPSProxy != nil {
			return s.HTTPSProxy
		}
		return s.SOCKSProxy
	}
}

func isLoopbackOrLocalHost(host string) bool {
	h := strings.Trim(strings.ToLower(strings.TrimSpace(host)), "[]")
	if h == "" {
		return false
	}
	if h == "localhost" || h == "127.0.0.1" || h == "::1" || h == "0.0.0.0" || strings.HasSuffix(h, ".local") {
		return true
	}
	if ip := net.ParseIP(h); ip != nil && ip.IsLoopback() {
		return true
	}
	return false
}

func matchProxyBypass(host string, rules []string, allowBareSuffix bool) bool {
	if len(rules) == 0 {
		return false
	}
	h := strings.Trim(strings.ToLower(strings.TrimSpace(host)), "[]")
	ip := net.ParseIP(h)
	for _, raw := range rules {
		rule := strings.ToLower(strings.TrimSpace(raw))
		if rule == "" {
			continue
		}
		if rule == "*" {
			return true
		}
		if rule == "<local>" {
			if ip == nil && !strings.Contains(h, ".") && !strings.Contains(h, ":") {
				return true
			}
			continue
		}
		if strings.Contains(rule, "/") && ip != nil {
			// Handle shorthand IPv4 CIDRs like macOS "169.254/16" without mangling IPv6 CIDRs like "fe80::/10".
			cidr := rule
			if parts := strings.SplitN(rule, "/", 2); len(parts) == 2 && !strings.Contains(parts[0], ":") {
				octets := strings.Split(parts[0], ".")
				for len(octets) < 4 {
					octets = append(octets, "0")
				}
				cidr = strings.Join(octets, ".") + "/" + parts[1]
			}
			if _, ipNet, err := net.ParseCIDR(cidr); err == nil && ipNet.Contains(ip) {
				return true
			}
			continue
		}
		// Strip optional :port on non-IPv6 host rules (e.g. "example.com:443").
		if !strings.HasPrefix(rule, "[") && strings.Count(rule, ":") == 1 {
			if ruleHost, _, err := net.SplitHostPort(rule); err == nil && ruleHost != "" {
				rule = ruleHost
			}
		}
		rule = strings.Trim(rule, "[]")
		if strings.HasPrefix(rule, "*.") {
			suffix := rule[1:] // ".example.com"
			if strings.HasSuffix(h, suffix) || h == rule[2:] {
				return true
			}
			continue
		}
		if strings.HasPrefix(rule, ".") {
			if strings.HasSuffix(h, rule) || h == rule[1:] {
				return true
			}
			continue
		}
		if h == rule {
			return true
		}
		if allowBareSuffix && ip == nil && net.ParseIP(rule) == nil && strings.HasSuffix(h, "."+rule) {
			return true
		}
	}
	return false
}

func isAllowedProxyScheme(scheme string) bool {
	switch strings.ToLower(strings.TrimSpace(scheme)) {
	case "http", "https", "socks5", "socks5h":
		return true
	default:
		return false
	}
}

func buildProxyURL(scheme, host, port string) *url.URL {
	h := strings.TrimSpace(host)
	p := strings.TrimSpace(port)
	if h == "" {
		return nil
	}
	if strings.Contains(h, "://") {
		if u, err := url.Parse(h); err == nil && u.Host != "" && isAllowedProxyScheme(u.Scheme) {
			return u
		}
		return nil
	}
	if !isAllowedProxyScheme(scheme) {
		return nil
	}
	hostPort := h
	if p != "" && p != "0" {
		hostPort = net.JoinHostPort(strings.Trim(h, "[]"), p)
	}
	u, err := url.Parse(scheme + "://" + hostPort)
	if err != nil || u.Host == "" {
		return nil
	}
	return u
}

// parseDarwinScutilProxy parses the textual output of `scutil --proxy`.
func parseDarwinScutilProxy(output string) systemProxyConfig {
	kv := make(map[string]string)
	var bypass []string
	inExceptions := false

	for _, rawLine := range strings.Split(output, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "ExceptionsList") && strings.Contains(line, "<array>") {
			inExceptions = true
			continue
		}
		if inExceptions {
			if line == "}" {
				inExceptions = false
				continue
			}
			if _, val, ok := strings.Cut(line, ":"); ok {
				if v := strings.TrimSpace(val); v != "" {
					bypass = append(bypass, v)
				}
			}
			continue
		}
		if k, v, ok := strings.Cut(line, ":"); ok {
			kv[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}

	var cfg systemProxyConfig
	cfg.Bypass = bypass
	if kv["HTTPEnable"] == "1" {
		cfg.HTTPProxy = buildProxyURL("http", kv["HTTPProxy"], kv["HTTPPort"])
	}
	if kv["HTTPSEnable"] == "1" {
		cfg.HTTPSProxy = buildProxyURL("http", kv["HTTPSProxy"], kv["HTTPSPort"])
	}
	if kv["SOCKSEnable"] == "1" {
		cfg.SOCKSProxy = buildProxyURL("socks5", kv["SOCKSProxy"], kv["SOCKSPort"])
	}
	return cfg
}

// parseWindowsProxyServer parses the Windows Internet Settings ProxyServer and ProxyOverride strings.
// ProxyServer may be either a single "host:port" or a semicolon-delimited map like
// "http=127.0.0.1:7890;https=127.0.0.1:7890;socks=127.0.0.1:7891".
func parseWindowsProxyServer(proxyServer, proxyOverride string) systemProxyConfig {
	var cfg systemProxyConfig
	for _, entry := range strings.Split(proxyOverride, ";") {
		if trimmed := strings.TrimSpace(entry); trimmed != "" {
			cfg.Bypass = append(cfg.Bypass, trimmed)
		}
	}

	raw := strings.TrimSpace(proxyServer)
	if raw == "" {
		return cfg
	}
	if !strings.Contains(raw, "=") {
		u := buildProxyURL("http", raw, "")
		cfg.HTTPProxy = u
		cfg.HTTPSProxy = u
		return cfg
	}

	for _, part := range strings.Split(raw, ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		val := strings.TrimSpace(v)
		if val == "" {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "http":
			cfg.HTTPProxy = buildProxyURL("http", val, "")
		case "https":
			cfg.HTTPSProxy = buildProxyURL("http", val, "")
		case "socks", "socks5":
			cfg.SOCKSProxy = buildProxyURL("socks5", val, "")
		}
	}
	return cfg
}

func (s systemProxyConfig) hasAnyProxy() bool {
	return s.HTTPProxy != nil || s.HTTPSProxy != nil || s.SOCKSProxy != nil
}

// parseLinuxGSettingsProxy parses the output of `gsettings list-recursively org.gnome.system.proxy`
// per GNOME GSettings Desktop Schemas (org.gnome.system.proxy):
// https://gitlab.gnome.org/GNOME/gsettings-desktop-schemas/-/blob/master/schemas/org.gnome.system.proxy.gschema.xml.in
func parseLinuxGSettingsProxy(output string) systemProxyConfig {
	kv := make(map[string]string)
	for _, rawLine := range strings.Split(output, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		fields := strings.SplitN(line, " ", 3)
		if len(fields) < 3 {
			continue
		}
		schema := strings.TrimSpace(fields[0])
		key := strings.TrimSpace(fields[1])
		val := strings.TrimSpace(fields[2])
		kv[schema+"."+key] = val
	}

	unquoteGVariant := func(s string) string {
		s = strings.TrimSpace(s)
		if len(s) >= 2 && ((s[0] == '\'' && s[len(s)-1] == '\'') || (s[0] == '"' && s[len(s)-1] == '"')) {
			return strings.TrimSpace(s[1 : len(s)-1])
		}
		return s
	}

	if !strings.EqualFold(unquoteGVariant(kv["org.gnome.system.proxy.mode"]), "manual") {
		return systemProxyConfig{}
	}

	var cfg systemProxyConfig
	if rawIgnore := strings.TrimSpace(kv["org.gnome.system.proxy.ignore-hosts"]); rawIgnore != "" && !strings.HasPrefix(rawIgnore, "@as") {
		trimmed := strings.Trim(rawIgnore, "[]")
		for _, part := range strings.Split(trimmed, ",") {
			if item := unquoteGVariant(part); item != "" {
				cfg.Bypass = append(cfg.Bypass, item)
			}
		}
	}

	cleanPort := func(raw string) string {
		// GVariant uint32/int32 values occasionally have a leading type annotation like "uint32 0".
		fields := strings.Fields(strings.TrimSpace(raw))
		if len(fields) == 0 {
			return ""
		}
		return fields[len(fields)-1]
	}

	httpHost := unquoteGVariant(kv["org.gnome.system.proxy.http.host"])
	httpPort := cleanPort(kv["org.gnome.system.proxy.http.port"])
	if httpHost != "" && httpPort != "" && httpPort != "0" {
		cfg.HTTPProxy = buildProxyURL("http", httpHost, httpPort)
	}

	httpsHost := unquoteGVariant(kv["org.gnome.system.proxy.https.host"])
	httpsPort := cleanPort(kv["org.gnome.system.proxy.https.port"])
	if httpsHost != "" && httpsPort != "" && httpsPort != "0" {
		cfg.HTTPSProxy = buildProxyURL("http", httpsHost, httpsPort)
	} else if strings.EqualFold(strings.TrimSpace(kv["org.gnome.system.proxy.use-same-proxy"]), "true") && cfg.HTTPProxy != nil {
		cfg.HTTPSProxy = cfg.HTTPProxy
	}

	socksHost := unquoteGVariant(kv["org.gnome.system.proxy.socks.host"])
	socksPort := cleanPort(kv["org.gnome.system.proxy.socks.port"])
	if socksHost != "" && socksPort != "" && socksPort != "0" {
		cfg.SOCKSProxy = buildProxyURL("socks5", socksHost, socksPort)
	}
	return cfg
}

// parseKDEProxyEntry parses a KDE kioslaverc proxy entry, supporting both standard URI form
// ("http://127.0.0.1:7890") and KDE kcm_proxy's space-separated port form ("http://127.0.0.1 7890"
// or "socks://127.0.0.1 1080").
func parseKDEProxyEntry(defaultScheme, raw string) *url.URL {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil
	}
	port := ""
	if fields := strings.Fields(s); len(fields) == 2 {
		s = fields[0]
		port = fields[1]
	}
	// Normalize "socks://" to "socks5://" so Go's net/http transport speaks SOCKS5.
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "socks://") {
		s = "socks5://" + s[len("socks://"):]
	}
	if strings.Contains(s, "://") && port != "" {
		if u, err := url.Parse(s); err == nil && u.Hostname() != "" && isAllowedProxyScheme(u.Scheme) {
			u.Host = net.JoinHostPort(u.Hostname(), port)
			return u
		}
		return nil
	}
	return buildProxyURL(defaultScheme, s, port)
}

// parseKDEKioslavercProxy parses KDE Plasma's ~/.config/kioslaverc [Proxy Settings] group
// per KDE Frameworks KIO KProtocolManager Proxy Configuration specification (ProxyType=1 = ManualProxy):
// https://invent.kde.org/frameworks/kio/-/blob/master/src/core/kprotocolmanager.cpp
func parseKDEKioslavercProxy(content string) systemProxyConfig {
	inProxyGroup := false
	kv := make(map[string]string)

	for _, rawLine := range strings.Split(content, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			group := strings.TrimSpace(line[1 : len(line)-1])
			inProxyGroup = strings.EqualFold(group, "Proxy Settings")
			continue
		}
		if !inProxyGroup {
			continue
		}
		if k, v, ok := strings.Cut(line, "="); ok {
			kv[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
		}
	}

	// ProxyType=1 is KDE's manual proxy configuration mode.
	if kv["proxytype"] != "1" {
		return systemProxyConfig{}
	}

	var cfg systemProxyConfig
	for _, entry := range strings.Split(kv["noproxyfor"], ",") {
		if trimmed := strings.TrimSpace(entry); trimmed != "" {
			cfg.Bypass = append(cfg.Bypass, trimmed)
		}
	}
	cfg.HTTPProxy = parseKDEProxyEntry("http", kv["httpproxy"])
	cfg.HTTPSProxy = parseKDEProxyEntry("http", kv["httpsproxy"])
	cfg.SOCKSProxy = parseKDEProxyEntry("socks5", kv["socksproxy"])
	return cfg
}

func readBoundedRegularFile(path string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxBytes {
		return nil, errors.New("skipping non-regular or oversized proxy config file")
	}
	return io.ReadAll(io.LimitReader(f, maxBytes))
}

// resolveLinuxDesktopProxy discovers active manual desktop proxy settings on Linux/BSD desktops
// across KDE Plasma (kioslaverc) and GNOME/Ubuntu/Cinnamon/MATE (gsettings org.gnome.system.proxy).
func resolveLinuxDesktopProxy(desktopEnv, xdgConfigHome, homeDir string, runGSettings func() (string, error)) systemProxyConfig {
	const maxProxyConfigBytes = 256 * 1024
	readKDE := func() systemProxyConfig {
		var candidates []string
		if trimmed := strings.TrimSpace(xdgConfigHome); trimmed != "" {
			candidates = append(candidates, filepath.Join(trimmed, "kioslaverc"))
		}
		if trimmed := strings.TrimSpace(homeDir); trimmed != "" {
			candidates = append(candidates,
				filepath.Join(trimmed, ".config", "kioslaverc"),
				filepath.Join(trimmed, ".kde", "share", "config", "kioslaverc"),
			)
		}
		for _, p := range candidates {
			if raw, err := readBoundedRegularFile(p, maxProxyConfigBytes); err == nil && len(raw) > 0 {
				if cfg := parseKDEKioslavercProxy(string(raw)); cfg.hasAnyProxy() {
					return cfg
				}
			}
		}
		return systemProxyConfig{}
	}

	readGNOME := func() systemProxyConfig {
		if runGSettings == nil {
			return systemProxyConfig{}
		}
		out, err := runGSettings()
		if err != nil || strings.TrimSpace(out) == "" {
			return systemProxyConfig{}
		}
		return parseLinuxGSettingsProxy(out)
	}

	if strings.Contains(strings.ToLower(desktopEnv), "kde") {
		if cfg := readKDE(); cfg.hasAnyProxy() {
			return cfg
		}
		return readGNOME()
	}
	if cfg := readGNOME(); cfg.hasAnyProxy() {
		return cfg
	}
	return readKDE()
}
