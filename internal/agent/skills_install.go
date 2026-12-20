package agent

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const (
	skillOriginFileName      = ".lapwing-skill.json"
	maxSkillZipBytes         = 25 << 20 // 25 MiB compressed archive limit
	maxSkillUnpackedBytes    = 32 << 20 // 32 MiB extracted per-skill limit
	maxTotalZipUnpackedBytes = 64 << 20 // 64 MiB cumulative unpacked limit per install
	maxSkillFilesPerSkill    = 500
	maxSkillScanDepth        = 6
)

var (
	githubAPIBaseURL      = "https://api.github.com"
	skillsRegistryBaseURL = "https://skills.sh"
	githubSlugSegRegex    = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
	skillSanitizeRegex    = regexp.MustCompile(`[^A-Za-z0-9._-]+`)
)

// DiscoveredSkill describes one candidate skill found inside a GitHub repo, ZIP archive, or local folder.
type DiscoveredSkill struct {
	Name             string `json:"name"`
	Description      string `json:"description,omitempty"`
	Subpath          string `json:"subpath"`
	FileCount        int    `json:"file_count"`
	AlreadyInstalled bool   `json:"already_installed"`
}

// SkillSearchHit is one search result from skills.sh.
type SkillSearchHit struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Source      string `json:"source"`
	SkillID     string `json:"skill_id"`
	Installs    int64  `json:"installs"`
	Installable bool   `json:"installable"`
}

// SkillInstallResult reports which skills were installed or skipped and any per-agent linking errors.
type SkillInstallResult struct {
	Installed   []string          `json:"installed"`
	Skipped     []string          `json:"skipped"`
	AgentErrors map[string]string `json:"agent_errors,omitempty"`
}

func readSkillOrigin(dir string) *SkillOrigin {
	raw, err := os.ReadFile(filepath.Join(dir, skillOriginFileName))
	if err != nil {
		return nil
	}
	var o SkillOrigin
	if json.Unmarshal(raw, &o) != nil || o.Type == "" {
		return nil
	}
	return &o
}

func writeSkillOrigin(dir string, origin SkillOrigin) error {
	b, err := json.MarshalIndent(origin, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, skillOriginFileName), append(b, '\n'), 0o600)
}

// isGitHubRepoSlug reports whether s is a plain "owner/repo" GitHub slug (excluding domains like "open.feishu.cn").
func isGitHubRepoSlug(s string) bool {
	parts := strings.Split(strings.Trim(strings.TrimSpace(s), "/"), "/")
	if len(parts) != 2 {
		return false
	}
	owner, repo := parts[0], parts[1]
	if owner == "" || repo == "" || strings.Contains(owner, ".") || owner == ".." || repo == ".." {
		return false
	}
	return githubSlugSegRegex.MatchString(owner) && githubSlugSegRegex.MatchString(repo)
}

// ParseGitHubSource parses shorthand ("owner/repo", "owner/repo@ref", "owner/repo/subpath")
// or full GitHub URLs ("https://github.com/owner/repo[/tree|blob/<ref>/<subpath>]").
func ParseGitHubSource(input string) (repo, ref, subpath string, err error) {
	raw := strings.TrimSpace(input)
	if raw == "" {
		return "", "", "", errors.New("GitHub repository is required (e.g. owner/repo)")
	}
	if strings.HasPrefix(raw, "http://") || strings.HasPrefix(raw, "https://") {
		u, perr := url.Parse(raw)
		if perr != nil || !strings.EqualFold(u.Host, "github.com") {
			return "", "", "", errors.New("only github.com URLs or owner/repo shorthand are supported")
		}
		segs := strings.Split(strings.Trim(u.Path, "/"), "/")
		if len(segs) < 2 {
			return "", "", "", errors.New("GitHub URL must include owner and repository")
		}
		owner := segs[0]
		repoName := strings.TrimSuffix(segs[1], ".git")
		if !isGitHubRepoSlug(owner + "/" + repoName) {
			return "", "", "", fmt.Errorf("invalid GitHub repository %q", owner+"/"+repoName)
		}
		repo = owner + "/" + repoName
		if len(segs) >= 4 && (segs[2] == "tree" || segs[2] == "blob") {
			ref = segs[3]
			if len(segs) > 4 {
				sub := path.Clean(strings.Join(segs[4:], "/"))
				if segs[2] == "blob" && strings.EqualFold(path.Base(sub), "SKILL.md") {
					sub = path.Dir(sub)
				}
				if sub != "." && sub != "" {
					subpath = strings.TrimPrefix(sub, "/")
				}
			}
		}
		return repo, ref, subpath, nil
	}

	// Shorthand: owner/repo[@ref][/subpath]
	cleaned := strings.Trim(raw, "/")
	cleaned = strings.TrimPrefix(cleaned, "github.com/")
	segs := strings.Split(cleaned, "/")
	if len(segs) < 2 {
		return "", "", "", errors.New("expected owner/repo or a https://github.com/owner/repo URL")
	}
	owner := segs[0]
	repoSeg := segs[1]
	if at := strings.IndexByte(repoSeg, '@'); at > 0 {
		ref = strings.TrimSpace(repoSeg[at+1:])
		repoSeg = repoSeg[:at]
	}
	repoSeg = strings.TrimSuffix(repoSeg, ".git")
	if !isGitHubRepoSlug(owner + "/" + repoSeg) {
		return "", "", "", fmt.Errorf("invalid GitHub repository %q", owner+"/"+repoSeg)
	}
	repo = owner + "/" + repoSeg
	if len(segs) > 2 {
		sub := path.Clean(strings.Join(segs[2:], "/"))
		if sub != "." && sub != "" && !strings.HasPrefix(sub, "..") {
			subpath = strings.TrimPrefix(sub, "/")
		}
	}
	return repo, ref, subpath, nil
}

// SearchSkillsRegistry queries skills.sh's public search endpoint.
func SearchSkillsRegistry(ctx context.Context, client *http.Client, query string, limit int) ([]SkillSearchHit, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		q = "skill"
	}
	if limit <= 0 || limit > 40 {
		limit = 20
	}
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	endpoint := fmt.Sprintf("%s/api/search?q=%s&limit=%d", strings.TrimRight(skillsRegistryBaseURL, "/"), url.QueryEscape(q), limit)
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "OpenLapwing/1.0")
	safeClient := *client
	safeClient.CheckRedirect = func(rReq *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		if len(via) > 0 && (!strings.EqualFold(rReq.URL.Scheme, via[0].URL.Scheme) || !strings.EqualFold(rReq.URL.Host, via[0].URL.Host)) {
			return errors.New("blocked cross-origin redirect from skills.sh")
		}
		return nil
	}
	resp, err := safeClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to reach skills.sh: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("skills.sh returned HTTP %d", resp.StatusCode)
	}
	var parsed struct {
		Skills []struct {
			ID       string `json:"id"`
			Name     string `json:"name"`
			Source   string `json:"source"`
			SkillID  string `json:"skillId"`
			Installs int64  `json:"installs"`
		} `json:"skills"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("invalid skills.sh response: %w", err)
	}
	out := make([]SkillSearchHit, 0, len(parsed.Skills))
	for _, it := range parsed.Skills {
		name := strings.TrimSpace(it.Name)
		if name == "" {
			name = strings.TrimSpace(it.SkillID)
		}
		if name == "" {
			continue
		}
		out = append(out, SkillSearchHit{
			ID:          it.ID,
			Name:        name,
			Source:      it.Source,
			SkillID:     it.SkillID,
			Installs:    it.Installs,
			Installable: isGitHubRepoSlug(it.Source),
		})
	}
	return out, nil
}

func fetchGitHubZipball(ctx context.Context, client *http.Client, repo, ref string) ([]byte, error) {
	if !isGitHubRepoSlug(repo) {
		return nil, fmt.Errorf("invalid GitHub repo %q", repo)
	}
	if client == nil {
		client = &http.Client{Timeout: 45 * time.Second}
	}
	reqCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	u := strings.TrimRight(githubAPIBaseURL, "/") + "/repos/" + repo + "/zipball"
	if strings.TrimSpace(ref) != "" {
		u += "/" + url.PathEscape(strings.TrimSpace(ref))
	}
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "OpenLapwing/1.0")
	safeClient := *client
	safeClient.CheckRedirect = func(rReq *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		if len(via) > 0 && strings.EqualFold(rReq.URL.Host, via[0].URL.Host) && strings.EqualFold(rReq.URL.Scheme, via[0].URL.Scheme) {
			return nil
		}
		host := strings.ToLower(rReq.URL.Hostname())
		if !strings.EqualFold(rReq.URL.Scheme, "https") {
			return errors.New("blocked non-HTTPS redirect from GitHub")
		}
		switch host {
		case "api.github.com", "codeload.github.com", "github.com", "objects.githubusercontent.com":
			return nil
		default:
			return fmt.Errorf("blocked redirect to untrusted host %q", host)
		}
	}
	resp, err := safeClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to download %s: %w", repo, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("GitHub repository %q (ref %q) not found or private", repo, ref)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("GitHub returned HTTP %d for %s", resp.StatusCode, repo)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxSkillZipBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxSkillZipBytes {
		return nil, fmt.Errorf("repository archive exceeds %d MiB limit", maxSkillZipBytes>>20)
	}
	return data, nil
}

// sanitizeZipRelPath strips any archive root prefix and rejects path traversal.
func sanitizeZipRelPath(raw string) (string, error) {
	s := strings.ReplaceAll(raw, `\`, "/")
	if strings.HasPrefix(s, "/") || strings.Contains(s, ":") {
		return "", fmt.Errorf("unsafe archive path %q", raw)
	}
	clean := path.Clean(s)
	if clean == "." || clean == "" {
		return "", nil
	}
	if clean == ".." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("path traversal in archive: %q", raw)
	}
	return clean, nil
}

// detectSingleTopDir returns the shared top-level directory prefix (e.g. "repo-abc123") if every entry lives under it.
func detectSingleTopDir(files []*zip.File) string {
	top := ""
	for _, f := range files {
		clean, err := sanitizeZipRelPath(f.Name)
		if err != nil || clean == "" {
			continue
		}
		if strings.HasPrefix(clean, "__MACOSX") {
			continue
		}
		seg := clean
		if idx := strings.IndexByte(clean, '/'); idx >= 0 {
			seg = clean[:idx]
		} else if !f.FileInfo().IsDir() {
			return ""
		}
		if top == "" {
			top = seg
		} else if top != seg {
			return ""
		}
	}
	return top
}

func parseSkillFrontmatterBytes(b []byte) (name, desc string) {
	sc := bufio.NewScanner(bytes.NewReader(b))
	inFront := false
	for i := 0; sc.Scan() && i < 60; i++ {
		line := strings.TrimSpace(sc.Text())
		if i == 0 {
			if line != "---" {
				return "", ""
			}
			inFront = true
			continue
		}
		if line == "---" && inFront {
			break
		}
		if strings.HasPrefix(line, "name:") && name == "" {
			v := strings.Trim(strings.TrimSpace(strings.TrimPrefix(line, "name:")), `"'`)
			name = v
		}
		if strings.HasPrefix(line, "description:") && desc == "" {
			v := strings.Trim(strings.TrimSpace(strings.TrimPrefix(line, "description:")), `"'`)
			if v != ">" && v != "|" && v != ">-" && v != "|-" {
				desc = v
			}
		}
	}
	return name, desc
}

func normalizeSkillName(preferred, fallback string) string {
	for _, cand := range []string{preferred, fallback} {
		c := strings.TrimSpace(cand)
		c = skillSanitizeRegex.ReplaceAllString(c, "-")
		c = strings.Trim(c, ".-_")
		if len(c) > 64 {
			c = c[:64]
		}
		if isValidSkillName(c) {
			return c
		}
	}
	return ""
}

func existingInstalledSkillSet() map[string]bool {
	_, skills := ScanSkills()
	out := make(map[string]bool, len(skills))
	for _, s := range skills {
		out[strings.ToLower(s.Name)] = true
	}
	return out
}

type zipSkillEntry struct {
	disc  DiscoveredSkill
	files []*zip.File
	// prefix is the stripped path prefix inside the zip (excluding topDir) for this skill's directory.
	prefix string
}

func scanZipForSkills(zipBytes []byte, subpathFilter string) ([]zipSkillEntry, string, error) {
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		return nil, "", fmt.Errorf("invalid ZIP archive: %w", err)
	}
	const maxZipArchiveEntries = 2000
	if len(zr.File) > maxZipArchiveEntries {
		return nil, "", fmt.Errorf("ZIP archive contains too many entries (%d > %d)", len(zr.File), maxZipArchiveEntries)
	}
	topDir := detectSingleTopDir(zr.File)
	filter := strings.Trim(strings.TrimSpace(subpathFilter), "/")

	type normFile struct {
		f   *zip.File
		rel string
	}
	var all []normFile
	skillDirs := map[string]*zip.File{}

	for _, f := range zr.File {
		if f.Mode()&os.ModeSymlink != 0 {
			continue // never unpack symlinks from untrusted archives
		}
		clean, err := sanitizeZipRelPath(f.Name)
		if err != nil {
			return nil, "", err
		}
		if clean == "" || strings.HasPrefix(clean, "__MACOSX") {
			continue
		}
		rel := clean
		if topDir != "" {
			if rel == topDir {
				continue
			}
			rel = strings.TrimPrefix(rel, topDir+"/")
		}
		if rel == "" || f.FileInfo().IsDir() {
			continue
		}
		all = append(all, normFile{f: f, rel: rel})
		if path.Base(rel) == "SKILL.md" {
			dir := path.Dir(rel)
			if dir == "." {
				dir = ""
			}
			if filter != "" && dir != filter && !strings.HasPrefix(dir, filter+"/") {
				continue
			}
			// Skip hidden/vendor directories.
			skip := false
			for _, seg := range strings.Split(dir, "/") {
				if seg == "" {
					continue
				}
				if strings.HasPrefix(seg, ".") || seg == "node_modules" {
					skip = true
					break
				}
			}
			if skip || (dir != "" && strings.Count(dir, "/")+1 > maxSkillScanDepth) {
				continue
			}
			skillDirs[dir] = f
		}
	}
	if len(skillDirs) == 0 {
		return nil, topDir, errors.New("no SKILL.md found in archive")
	}

	installed := existingInstalledSkillSet()
	dirs := make([]string, 0, len(skillDirs))
	for d := range skillDirs {
		dirs = append(dirs, d)
	}
	sort.Strings(dirs)

	entries := make([]zipSkillEntry, 0, len(dirs))
	for _, dir := range dirs {
		sf := skillDirs[dir]
		rc, err := sf.Open()
		if err != nil {
			continue
		}
		mdBytes, _ := io.ReadAll(io.LimitReader(rc, 16*1024))
		_ = rc.Close()

		fmName, fmDesc := parseSkillFrontmatterBytes(mdBytes)
		fallback := path.Base(dir)
		if dir == "" {
			fallback = topDir
		}
		name := normalizeSkillName(fmName, fallback)
		if name == "" {
			continue
		}
		var matched []*zip.File
		prefix := ""
		if dir != "" {
			prefix = dir + "/"
		}
		for _, nf := range all {
			if dir == "" || strings.HasPrefix(nf.rel, prefix) {
				matched = append(matched, nf.f)
			}
		}
		entries = append(entries, zipSkillEntry{
			disc: DiscoveredSkill{
				Name:             name,
				Description:      fmDesc,
				Subpath:          dir,
				FileCount:        len(matched),
				AlreadyInstalled: installed[strings.ToLower(name)],
			},
			files:  matched,
			prefix: prefix,
		})
	}
	if len(entries) == 0 {
		return nil, topDir, errors.New("no valid skills found in archive")
	}
	return entries, topDir, nil
}

// PreviewZipSkills inspects an uploaded ZIP archive without modifying disk.
func PreviewZipSkills(zipBytes []byte) ([]DiscoveredSkill, error) {
	entries, _, err := scanZipForSkills(zipBytes, "")
	if err != nil {
		return nil, err
	}
	out := make([]DiscoveredSkill, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.disc)
	}
	return out, nil
}

// PreviewGitHubSkills downloads a GitHub repo zipball and lists all skills inside.
func PreviewGitHubSkills(ctx context.Context, client *http.Client, input string) (repo, ref string, skills []DiscoveredSkill, err error) {
	repo, ref, subpath, err := ParseGitHubSource(input)
	if err != nil {
		return "", "", nil, err
	}
	zipBytes, err := fetchGitHubZipball(ctx, client, repo, ref)
	if err != nil {
		return repo, ref, nil, err
	}
	entries, _, err := scanZipForSkills(zipBytes, subpath)
	if err != nil {
		return repo, ref, nil, err
	}
	out := make([]DiscoveredSkill, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.disc)
	}
	return repo, ref, out, nil
}

// PreviewLocalSkills inspects a local skill folder (or parent folder of multiple skills).
func PreviewLocalSkills(localPath string) ([]DiscoveredSkill, error) {
	clean := expandUserHomePath(localPath)
	if clean == "" {
		return nil, errors.New("local path is required")
	}
	st, err := os.Stat(clean)
	if err != nil || !st.IsDir() {
		return nil, fmt.Errorf("local directory %q not found", localPath)
	}
	installed := existingInstalledSkillSet()
	var dirs []string
	if _, err := os.Stat(filepath.Join(clean, "SKILL.md")); err == nil {
		dirs = []string{""}
	} else {
		children, err := os.ReadDir(clean)
		if err != nil {
			return nil, err
		}
		for _, c := range children {
			if !c.IsDir() || strings.HasPrefix(c.Name(), ".") {
				continue
			}
			if _, err := os.Stat(filepath.Join(clean, c.Name(), "SKILL.md")); err == nil {
				dirs = append(dirs, c.Name())
			}
		}
	}
	if len(dirs) == 0 {
		return nil, errors.New("no SKILL.md found in the selected folder")
	}
	sort.Strings(dirs)
	out := make([]DiscoveredSkill, 0, len(dirs))
	for _, sub := range dirs {
		full := clean
		fallback := filepath.Base(clean)
		if sub != "" {
			full = filepath.Join(clean, sub)
			fallback = sub
		}
		md, _ := os.ReadFile(filepath.Join(full, "SKILL.md"))
		fmName, fmDesc := parseSkillFrontmatterBytes(md)
		name := normalizeSkillName(fmName, fallback)
		if name == "" {
			continue
		}
		count := 0
		walked := 0
		_ = filepath.Walk(full, func(p string, info os.FileInfo, werr error) error {
			if werr != nil || info == nil {
				return nil
			}
			walked++
			if walked > 5000 {
				return filepath.SkipAll
			}
			if info.IsDir() {
				base := info.Name()
				if base == ".git" || base == "node_modules" {
					return filepath.SkipDir
				}
				return nil
			}
			count++
			return nil
		})
		out = append(out, DiscoveredSkill{
			Name:             name,
			Description:      fmDesc,
			Subpath:          sub,
			FileCount:        count,
			AlreadyInstalled: installed[strings.ToLower(name)],
		})
	}
	return out, nil
}

func backupSkillToArchive(srcDir, tag string) error {
	backupDir := filepath.Join(getGatewayPrivateDir(), "skill-backups")
	if err := os.MkdirAll(backupDir, 0o700); err != nil {
		return err
	}
	bak := filepath.Join(backupDir, fmt.Sprintf("%s-%d", tag, time.Now().UnixNano()))
	if err := os.Rename(srcDir, bak); err == nil {
		return nil
	}
	if err := copySkillDir(srcDir, bak); err != nil {
		return err
	}
	return os.RemoveAll(srcDir)
}

func extractZipSkillEntry(e zipSkillEntry, topDir, dstDir string) error {
	_, err := extractZipSkillEntryBounded(e, topDir, dstDir, maxSkillUnpackedBytes)
	return err
}

func extractZipSkillEntryBounded(e zipSkillEntry, topDir, dstDir string, maxBudget int64) (int64, error) {
	if len(e.files) > maxSkillFilesPerSkill {
		return 0, fmt.Errorf("skill %q exceeds %d file limit", e.disc.Name, maxSkillFilesPerSkill)
	}
	limit := int64(maxSkillUnpackedBytes)
	if maxBudget > 0 && maxBudget < limit {
		limit = maxBudget
	}
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return 0, err
	}
	var total int64
	for _, f := range e.files {
		clean, err := sanitizeZipRelPath(f.Name)
		if err != nil {
			return total, err
		}
		rel := clean
		if topDir != "" {
			rel = strings.TrimPrefix(rel, topDir+"/")
		}
		if e.prefix != "" {
			rel = strings.TrimPrefix(rel, e.prefix)
		}
		rel = path.Clean(rel)
		if rel == "." || rel == "" || strings.HasPrefix(rel, "..") {
			continue
		}
		if rel == skillOriginFileName || strings.HasPrefix(rel, skillOriginFileName+"/") {
			continue
		}
		target := filepath.Join(dstDir, filepath.FromSlash(rel))
		absDst, _ := filepath.Abs(dstDir)
		absTarget, _ := filepath.Abs(target)
		if !strings.HasPrefix(absTarget, absDst+string(os.PathSeparator)) {
			return total, fmt.Errorf("refusing to write outside skill directory: %q", rel)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return total, err
		}
		rc, err := f.Open()
		if err != nil {
			return total, err
		}
		perm := (f.Mode().Perm() & 0o755) | 0o600
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
		if err != nil {
			_ = rc.Close()
			return total, err
		}
		n, copyErr := io.Copy(out, io.LimitReader(rc, limit-total+1))
		_ = out.Close()
		_ = rc.Close()
		if copyErr != nil {
			return total, copyErr
		}
		total += n
		if total > limit {
			return total, fmt.Errorf("skill %q exceeds unpacked size limit", e.disc.Name)
		}
	}
	return total, nil
}

func matchesSkillSelection(disc DiscoveredSkill, selected map[string]bool) bool {
	if len(selected) == 0 {
		return true
	}
	base := strings.ToLower(path.Base(disc.Subpath))
	return selected[disc.Subpath] || selected[strings.ToLower(disc.Name)] || selected[disc.Name] || (base != "" && base != "." && selected[base])
}

// InstallSkillsFromZip extracts selected skills from a ZIP archive into ~/.lapwing/skills/ and enables them on targetAgents.
func InstallSkillsFromZip(zipBytes []byte, origin SkillOrigin, selected []string, targetAgents []string, overwrite bool) (*SkillInstallResult, error) {
	entries, topDir, err := scanZipForSkills(zipBytes, origin.Subpath)
	if err != nil {
		return nil, err
	}
	sel := map[string]bool{}
	for _, s := range selected {
		sel[strings.TrimSpace(s)] = true
		sel[strings.ToLower(strings.TrimSpace(s))] = true
	}

	lwDir := LapwingSkillsDir()
	if err := os.MkdirAll(lwDir, 0o755); err != nil {
		return nil, err
	}
	res := &SkillInstallResult{Installed: []string{}, Skipped: []string{}, AgentErrors: map[string]string{}}
	now := time.Now().Unix()
	var cumulativeBytes int64

	for _, e := range entries {
		if !matchesSkillSelection(e.disc, sel) {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(e.disc.Name), BuiltinMultimodalSkillName) {
			return nil, fmt.Errorf("cannot overwrite protected built-in skill %q", BuiltinMultimodalSkillName)
		}
		dst := filepath.Join(lwDir, e.disc.Name)
		if _, statErr := os.Lstat(dst); statErr == nil && !overwrite {
			res.Skipped = append(res.Skipped, e.disc.Name)
			continue
		}
		// Extract into staging temp dir FIRST so extraction errors never destroy an existing skill.
		tmp := dst + fmt.Sprintf(".tmp-%d", time.Now().UnixNano())
		remaining := int64(maxTotalZipUnpackedBytes) - cumulativeBytes
		if remaining <= 0 {
			return nil, fmt.Errorf("ZIP archive exceeds cumulative %d MiB unpacked limit", maxTotalZipUnpackedBytes>>20)
		}
		written, err := extractZipSkillEntryBounded(e, topDir, tmp, remaining)
		if err != nil {
			_ = os.RemoveAll(tmp)
			return nil, err
		}
		cumulativeBytes += written
		itemOrigin := origin
		itemOrigin.Subpath = e.disc.Subpath
		if itemOrigin.InstalledAt == 0 {
			itemOrigin.InstalledAt = now
		}
		itemOrigin.UpdatedAt = now
		if err := writeSkillOrigin(tmp, itemOrigin); err != nil {
			_ = os.RemoveAll(tmp)
			return nil, fmt.Errorf("failed to write skill origin metadata: %w", err)
		}

		agentMu.Lock()
		var swapErr error
		if _, statErr := os.Lstat(dst); statErr == nil {
			if !overwrite {
				agentMu.Unlock()
				_ = os.RemoveAll(tmp)
				res.Skipped = append(res.Skipped, e.disc.Name)
				continue
			}
			swapErr = backupSkillToArchive(dst, "lapwing-"+e.disc.Name)
		}
		if swapErr == nil {
			swapErr = os.Rename(tmp, dst)
		}
		agentMu.Unlock()
		if swapErr != nil {
			_ = os.RemoveAll(tmp)
			return nil, swapErr
		}
		res.Installed = append(res.Installed, e.disc.Name)
		for _, aid := range targetAgents {
			if skillsDirFor(aid) == "" {
				continue
			}
			if err := EnableSkill(e.disc.Name, aid); err != nil {
				res.AgentErrors[e.disc.Name+":"+aid] = err.Error()
			}
		}
	}
	if len(res.AgentErrors) == 0 {
		res.AgentErrors = nil
	}
	return res, nil
}

// InstallSkillsFromGitHub downloads a GitHub repository archive and installs the selected skills.
func InstallSkillsFromGitHub(ctx context.Context, client *http.Client, input string, selected []string, targetAgents []string, overwrite bool) (*SkillInstallResult, error) {
	repo, ref, subpath, err := ParseGitHubSource(input)
	if err != nil {
		return nil, err
	}
	zipBytes, err := fetchGitHubZipball(ctx, client, repo, ref)
	if err != nil {
		return nil, err
	}
	origin := SkillOrigin{Type: "github", Repo: repo, Ref: ref, Subpath: subpath}
	return InstallSkillsFromZip(zipBytes, origin, selected, targetAgents, overwrite)
}

// InstallSkillsFromLocal copies selected skills from a local folder into ~/.lapwing/skills/ and enables them on targetAgents.
func InstallSkillsFromLocal(localPath string, selected []string, targetAgents []string, overwrite bool) (*SkillInstallResult, error) {
	clean := expandUserHomePath(localPath)
	discovered, err := PreviewLocalSkills(clean)
	if err != nil {
		return nil, err
	}
	sel := map[string]bool{}
	for _, s := range selected {
		sel[strings.TrimSpace(s)] = true
		sel[strings.ToLower(strings.TrimSpace(s))] = true
	}
	lwDir := LapwingSkillsDir()
	if err := os.MkdirAll(lwDir, 0o755); err != nil {
		return nil, err
	}
	res := &SkillInstallResult{Installed: []string{}, Skipped: []string{}, AgentErrors: map[string]string{}}
	now := time.Now().Unix()

	for _, d := range discovered {
		if !matchesSkillSelection(d, sel) {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(d.Name), BuiltinMultimodalSkillName) {
			return nil, fmt.Errorf("cannot overwrite protected built-in skill %q", BuiltinMultimodalSkillName)
		}
		src := clean
		if d.Subpath != "" {
			src = filepath.Join(clean, d.Subpath)
		}
		dst := filepath.Join(lwDir, d.Name)
		if _, statErr := os.Lstat(dst); statErr == nil && !overwrite {
			res.Skipped = append(res.Skipped, d.Name)
			continue
		}
		// Copy into staging temp dir FIRST so copy failure (or src == dst) never destroys dst.
		tmp := dst + fmt.Sprintf(".tmp-%d", time.Now().UnixNano())
		if err := copySkillDir(src, tmp); err != nil {
			_ = os.RemoveAll(tmp)
			return nil, err
		}
		if err := writeSkillOrigin(tmp, SkillOrigin{
			Type:        "local",
			LocalPath:   src,
			InstalledAt: now,
			UpdatedAt:   now,
		}); err != nil {
			_ = os.RemoveAll(tmp)
			return nil, fmt.Errorf("failed to write skill origin metadata: %w", err)
		}
		agentMu.Lock()
		var swapErr error
		if _, statErr := os.Lstat(dst); statErr == nil {
			if !overwrite {
				agentMu.Unlock()
				_ = os.RemoveAll(tmp)
				res.Skipped = append(res.Skipped, d.Name)
				continue
			}
			swapErr = backupSkillToArchive(dst, "lapwing-"+d.Name)
		}
		if swapErr == nil {
			swapErr = os.Rename(tmp, dst)
		}
		agentMu.Unlock()
		if swapErr != nil {
			_ = os.RemoveAll(tmp)
			return nil, swapErr
		}
		res.Installed = append(res.Installed, d.Name)
		for _, aid := range targetAgents {
			if skillsDirFor(aid) == "" {
				continue
			}
			if err := EnableSkill(d.Name, aid); err != nil {
				res.AgentErrors[d.Name+":"+aid] = err.Error()
			}
		}
	}
	if len(res.AgentErrors) == 0 {
		res.AgentErrors = nil
	}
	return res, nil
}

// UpdateLapwingSkill re-downloads a GitHub-installed Lapwing skill in place (all existing agent symlinks stay intact).
func UpdateLapwingSkill(ctx context.Context, client *http.Client, name string) error {
	if !isValidSkillName(name) {
		return fmt.Errorf("invalid skill name %q", name)
	}
	dst := filepath.Join(LapwingSkillsDir(), name)
	origin := readSkillOrigin(dst)
	if origin == nil || origin.Type != "github" || origin.Repo == "" {
		return fmt.Errorf("skill %q was not installed from GitHub and cannot be auto-updated", name)
	}
	zipBytes, err := fetchGitHubZipball(ctx, client, origin.Repo, origin.Ref)
	if err != nil {
		return err
	}
	entries, topDir, err := scanZipForSkills(zipBytes, origin.Subpath)
	if err != nil {
		return err
	}
	var chosen *zipSkillEntry
	for i := range entries {
		if entries[i].disc.Subpath == origin.Subpath || strings.EqualFold(entries[i].disc.Name, name) {
			chosen = &entries[i]
			break
		}
	}
	if chosen == nil && len(entries) == 1 {
		chosen = &entries[0]
	}
	if chosen == nil {
		return fmt.Errorf("skill %q no longer found in %s", name, origin.Repo)
	}

	tmp := dst + fmt.Sprintf(".upd-%d", time.Now().UnixNano())
	if err := extractZipSkillEntry(*chosen, topDir, tmp); err != nil {
		_ = os.RemoveAll(tmp)
		return err
	}
	origin.UpdatedAt = time.Now().Unix()
	if err := writeSkillOrigin(tmp, *origin); err != nil {
		_ = os.RemoveAll(tmp)
		return fmt.Errorf("failed to write skill origin metadata: %w", err)
	}
	agentMu.Lock()
	defer agentMu.Unlock()
	if err := backupSkillToArchive(dst, "lapwing-update-"+name); err != nil {
		_ = os.RemoveAll(tmp)
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.RemoveAll(tmp)
		return err
	}
	return nil
}

// UninstallLapwingSkill unlinks all agents pointing to ~/.lapwing/skills/<name> and archives the skill folder to skill-backups/.
func UninstallLapwingSkill(name string) error {
	if !isValidSkillName(name) {
		return fmt.Errorf("invalid skill name %q", name)
	}
	if strings.EqualFold(strings.TrimSpace(name), BuiltinMultimodalSkillName) {
		return fmt.Errorf("built-in skill %q cannot be uninstalled; toggle it off per agent instead", BuiltinMultimodalSkillName)
	}
	dst := filepath.Join(LapwingSkillsDir(), name)
	if _, err := os.Stat(dst); errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("Lapwing-managed skill %q not found", name)
	}
	dstReal, _ := filepath.EvalSymlinks(dst)
	agentMu.Lock()
	defer agentMu.Unlock()
	for _, aid := range SupportedSkillAgents() {
		link := filepath.Join(skillsDirFor(aid), name)
		li, err := os.Lstat(link)
		if err != nil || li.Mode()&os.ModeSymlink == 0 {
			continue
		}
		if r, rerr := filepath.EvalSymlinks(link); rerr == nil && dstReal != "" && r == dstReal {
			_ = os.Remove(link)
		}
	}
	return backupSkillToArchive(dst, "lapwing-uninstall-"+name)
}
