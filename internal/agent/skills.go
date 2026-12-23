package agent

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

// Skill management: Lapwing never owns a private copy. It discovers the skill folders that already
// exist in each agent's skills directory (including ones another tool such as CC Switch symlinked there)
// and lets the user enable a skill for another agent by linking to the same source folder.

// ErrSkillIsRealDir is returned when disabling would remove a real (non-symlink) skill folder
// without the caller confirming that it should be moved to the backup directory.
var ErrSkillIsRealDir = errors.New("skill is a real folder, not a link; confirm to back it up and remove it")

// ErrSkillConflict is returned when the destination already contains something we did not create.
var ErrSkillConflict = errors.New("destination already exists")

type SkillAgent struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Dir      string `json:"dir"`
	Detected bool   `json:"detected"`
}

type SkillCell struct {
	Present bool   `json:"present"`
	Kind    string `json:"kind,omitempty"` // "symlink" | "dir"
	Target  string `json:"target,omitempty"`
	Broken  bool   `json:"broken,omitempty"`
	Path    string `json:"path,omitempty"`
	// IsSource marks a real folder that is the link target for this skill (other agents point at it).
	IsSource bool `json:"is_source,omitempty"`
	// IsCopy marks a real folder that is a standalone copy of a skill whose source lives elsewhere.
	IsCopy bool `json:"is_copy,omitempty"`
	// Dependents lists agent ids whose symlink resolves to this real folder.
	Dependents []string `json:"dependents,omitempty"`
}

type SkillOrigin struct {
	Type        string `json:"type"` // "github" | "zip" | "local"
	Repo        string `json:"repo,omitempty"`
	Ref         string `json:"ref,omitempty"`
	Subpath     string `json:"subpath,omitempty"`
	LocalPath   string `json:"local_path,omitempty"`
	InstalledAt int64  `json:"installed_at,omitempty"`
	UpdatedAt   int64  `json:"updated_at,omitempty"`
}

type SkillInfo struct {
	Name        string               `json:"name"`
	Description string               `json:"description,omitempty"`
	Source      string               `json:"source,omitempty"`
	ManagedBy   string               `json:"managed_by,omitempty"` // "cc-switch" | "lapwing" | ""
	Builtin     bool                 `json:"builtin,omitempty"`
	Origin      *SkillOrigin         `json:"origin,omitempty"`
	Cells       map[string]SkillCell `json:"cells"`
}

// LapwingSkillsDir returns the canonical directory where OpenLapwing stores skills it installs.
func LapwingSkillsDir() string {
	return filepath.Join(getGatewayPrivateDir(), "skills")
}

func ccSwitchSkillsDir() string {
	home := getHomeDir()
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".cc-switch", "skills")
}

func skillSourcesFilePath() string {
	priv := getGatewayPrivateDir()
	if priv == "" {
		return ""
	}
	return filepath.Join(priv, "skill-sources.json")
}

func canonicalPath(p string) string {
	if p == "" {
		return ""
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return filepath.Clean(r)
	}
	if abs, err := filepath.Abs(p); err == nil {
		return filepath.Clean(abs)
	}
	return filepath.Clean(p)
}

func normalizeForCompare(p string) string {
	s := filepath.ToSlash(p)
	if runtime.GOOS == "windows" {
		s = strings.ToLower(s)
	}
	return s
}

func sameCanonicalPath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return normalizeForCompare(canonicalPath(a)) == normalizeForCompare(canonicalPath(b))
}

func isPathWithin(path, root string) bool {
	if path == "" || root == "" {
		return false
	}
	cp := normalizeForCompare(canonicalPath(path))
	cr := strings.TrimRight(normalizeForCompare(canonicalPath(root)), "/")
	if cr == "" {
		return false
	}
	return cp == cr || strings.HasPrefix(cp, cr+"/")
}

func isValidSkillDir(dir string) bool {
	if dir == "" {
		return false
	}
	st, err := os.Stat(dir)
	if err != nil || !st.IsDir() {
		return false
	}
	md, err := os.Stat(filepath.Join(dir, "SKILL.md"))
	return err == nil && !md.IsDir()
}

func loadExternalSkillSources() map[string]string {
	p := skillSourcesFilePath()
	if p == "" {
		return map[string]string{}
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return map[string]string{}
	}
	var out map[string]string
	if json.Unmarshal(raw, &out) != nil || out == nil {
		return map[string]string{}
	}
	return out
}

// rememberExternalSkillSource records the resolved source directory of an external symlinked skill
// (outside all agent dirs, ~/.lapwing/skills/, and ~/.cc-switch/skills/) so disabling it on all agents
// does not make it vanish from OpenLapwing.
func rememberExternalSkillSource(name, linkPath string) {
	if !isValidSkillName(name) {
		return
	}
	resolved, err := filepath.EvalSymlinks(linkPath)
	if err != nil || !filepath.IsAbs(resolved) || !isValidSkillDir(resolved) {
		return
	}
	if isPathWithin(resolved, LapwingSkillsDir()) || isPathWithin(resolved, ccSwitchSkillsDir()) {
		return
	}
	for _, id := range SupportedSkillAgents() {
		if isPathWithin(resolved, skillsDirFor(id)) {
			return
		}
	}
	p := skillSourcesFilePath()
	if p == "" {
		return
	}
	sources := loadExternalSkillSources()
	if sources[name] == resolved {
		return
	}
	sources[name] = resolved
	data, err := json.MarshalIndent(sources, "", "  ")
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(p), 0o700)
	_ = writeFileAtomic(p, append(data, '\n'), 0o600)
}

// SupportedSkillAgents lists agents with a documented skills directory (claude/codex/agy verified locally).
func SupportedSkillAgents() []string {
	return []string{"codex", "claude", "opencode", "agy", "pi", "openclaw", "hermes"}
}

func skillsDirFor(id string) string {
	switch id {
	case "claude":
		if custom := strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR")); custom != "" {
			return filepath.Join(custom, "skills")
		}
		return filepath.Join(getHomeDir(), ".claude", "skills")
	case "codex":
		if custom := strings.TrimSpace(os.Getenv("CODEX_HOME")); custom != "" {
			return filepath.Join(custom, "skills")
		}
		return filepath.Join(getHomeDir(), ".codex", "skills")
	case "agy":
		return filepath.Join(getHomeDir(), ".gemini", "config", "skills")
	case "opencode":
		return filepath.Join(filepath.Dir(mcpConfigPathFor("opencode")), "skills")
	case "pi":
		return filepath.Join(GetPiAgentDir(), "skills")
	case "openclaw":
		return filepath.Join(filepath.Dir(GetOpenClawConfigPath()), "skills")
	case "hermes":
		return filepath.Join(filepath.Dir(GetHermesConfigPath()), "skills")
	}
	return ""
}

func skillAgentName(id string) string {
	switch id {
	case "claude":
		return "Claude Code"
	case "codex":
		return "Codex"
	case "agy":
		return "Antigravity CLI"
	}
	if n := mcpAgentDisplayName(id); n != "" {
		return n
	}
	return id
}

// SkillsDir exposes the skills directory of a supported agent ("" if unsupported).
func SkillsDir(id string) string { return skillsDirFor(id) }

func isValidSkillName(name string) bool {
	if name == "" || strings.HasPrefix(name, ".") || strings.ContainsAny(name, `/\:`) || name == ".." {
		return false
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

func skillManagedBy(source string) string {
	s := normalizeForCompare(source)
	lw := strings.TrimRight(normalizeForCompare(LapwingSkillsDir()), "/")
	switch {
	case lw != "" && (strings.HasPrefix(s, lw+"/") || s == lw):
		return "lapwing"
	case strings.Contains(s, "/.cc-switch/"):
		return "cc-switch"
	case strings.Contains(s, "/.lapwing/skills/"):
		return "lapwing"
	}
	return ""
}

// skillDescription reads the `description:` field of SKILL.md's frontmatter (first line only).
func skillDescription(dir string) string {
	f, err := os.Open(filepath.Join(dir, "SKILL.md"))
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(io.LimitReader(f, 8192))
	inFront := false
	for i := 0; sc.Scan() && i < 60; i++ {
		line := strings.TrimSpace(sc.Text())
		if i == 0 {
			if line != "---" {
				return ""
			}
			inFront = true
			continue
		}
		if line == "---" && inFront {
			return ""
		}
		if strings.HasPrefix(line, "description:") {
			v := strings.TrimSpace(strings.TrimPrefix(line, "description:"))
			v = strings.Trim(v, `"'`)
			if v == ">" || v == "|" || v == ">-" || v == "|-" {
				return ""
			}
			return v
		}
	}
	return ""
}

// ScanSkills discovers skills across all supported agents.
func ScanSkills() ([]SkillAgent, []SkillInfo) {
	agents := []SkillAgent{}
	byName := map[string]*SkillInfo{}
	for _, id := range SupportedSkillAgents() {
		dir := skillsDirFor(id)
		st, statErr := os.Stat(filepath.Dir(dir))
		agents = append(agents, SkillAgent{ID: id, Name: skillAgentName(id), Dir: dir, Detected: statErr == nil && st.IsDir()})
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			name := e.Name()
			if !isValidSkillName(name) {
				continue
			}
			p := filepath.Join(dir, name)
			li, err := os.Lstat(p)
			if err != nil {
				continue
			}
			cell := SkillCell{Present: true, Kind: "dir", Path: p}
			resolved := p
			if li.Mode()&os.ModeSymlink != 0 {
				cell.Kind = "symlink"
				cell.Target, _ = os.Readlink(p)
				if r, err := filepath.EvalSymlinks(p); err == nil {
					resolved = r
				} else {
					cell.Broken = true
				}
			} else if !li.IsDir() {
				continue
			}
			if !cell.Broken {
				if _, err := os.Stat(filepath.Join(resolved, "SKILL.md")); err != nil {
					continue // not a skill folder
				}
			}
			info := byName[name]
			if info == nil {
				info = &SkillInfo{Name: name, Cells: map[string]SkillCell{}}
				byName[name] = info
			}
			info.Cells[id] = cell
			if !cell.Broken {
				// Prefer a shared (symlink-resolved) source over a plain folder.
				if info.Source == "" || (cell.Kind == "symlink" && skillManagedBy(info.Source) == "" && skillManagedBy(resolved) != "") {
					info.Source = resolved
				}
				if info.Description == "" {
					info.Description = skillDescription(resolved)
				}
			}
		}
	}
	// Also discover skills stored in OpenLapwing's own managed directory (~/.lapwing/skills/) so
	// installed skills stay visible even when switched off for all agents.
	if lwDir := LapwingSkillsDir(); lwDir != "" {
		if entries, err := os.ReadDir(lwDir); err == nil {
			for _, e := range entries {
				name := e.Name()
				if !isValidSkillName(name) || !e.IsDir() {
					continue
				}
				p := filepath.Join(lwDir, name)
				if _, err := os.Stat(filepath.Join(p, "SKILL.md")); err != nil {
					continue
				}
				info := byName[name]
				if info == nil {
					info = &SkillInfo{Name: name, Cells: map[string]SkillCell{}}
					byName[name] = info
				}
				if info.Source == "" || skillManagedBy(info.Source) == "" {
					info.Source = p
				}
				if info.Description == "" {
					info.Description = skillDescription(p)
				}
				if origin := readSkillOrigin(p); origin != nil {
					info.Origin = origin
				}
			}
		}
	}
	// Read-only discovery of CC Switch's shared skills directory so CC Switch skills remain
	// visible and re-enableable even when toggled off for all agents.
	if ccDir := ccSwitchSkillsDir(); ccDir != "" {
		if entries, err := os.ReadDir(ccDir); err == nil {
			for _, e := range entries {
				name := e.Name()
				if !isValidSkillName(name) {
					continue
				}
				p := filepath.Join(ccDir, name)
				if !isValidSkillDir(p) {
					continue
				}
				resolved := canonicalPath(p)
				info := byName[name]
				if info == nil {
					info = &SkillInfo{Name: name, Cells: map[string]SkillCell{}}
					byName[name] = info
				}
				if info.Source == "" {
					info.Source = resolved
				}
				if info.Description == "" {
					info.Description = skillDescription(resolved)
				}
			}
		}
	}
	// Also surface previously disabled external symlink skills whose source directory still exists.
	for name, src := range loadExternalSkillSources() {
		if !isValidSkillName(name) || !filepath.IsAbs(src) || !isValidSkillDir(src) {
			continue
		}
		resolved := canonicalPath(src)
		info := byName[name]
		if info == nil {
			info = &SkillInfo{Name: name, Cells: map[string]SkillCell{}}
			byName[name] = info
		}
		if info.Source == "" {
			info.Source = resolved
		}
		if info.Description == "" {
			info.Description = skillDescription(resolved)
		}
	}
	out := make([]SkillInfo, 0, len(byName))
	for _, info := range byName {
		info.ManagedBy = skillManagedBy(info.Source)
		if info.Origin == nil && info.ManagedBy == "lapwing" {
			info.Origin = readSkillOrigin(info.Source)
		}
		for _, id := range SupportedSkillAgents() {
			if _, ok := info.Cells[id]; !ok {
				info.Cells[id] = SkillCell{}
			}
		}
		annotateSkillCells(info)
		out = append(out, *info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return agents, out
}

// annotateSkillCells marks which real folders are link sources (with dependents) and which are copies.
func annotateSkillCells(info *SkillInfo) {
	// First compute dependents for every real folder cell.
	realPaths := map[string]string{}
	for id, c := range info.Cells {
		if !c.Present || c.Broken {
			continue
		}
		if r, err := filepath.EvalSymlinks(c.Path); err == nil {
			realPaths[id] = r
		}
	}
	bestDepID := ""
	bestDepCount := 0
	for id, c := range info.Cells {
		if !c.Present || c.Broken || c.Kind != "dir" {
			continue
		}
		own := realPaths[id]
		if own == "" {
			continue
		}
		for oid, oc := range info.Cells {
			if oid != id && oc.Present && !oc.Broken && oc.Kind == "symlink" && realPaths[oid] == own {
				c.Dependents = append(c.Dependents, oid)
			}
		}
		sort.Strings(c.Dependents)
		if len(c.Dependents) > bestDepCount {
			bestDepCount = len(c.Dependents)
			bestDepID = id
		}
		info.Cells[id] = c
	}
	// If no managed shared source (like CC Switch) is set and a real folder has active dependents, prefer it as Source.
	if skillManagedBy(info.Source) == "" && bestDepID != "" {
		info.Source = info.Cells[bestDepID].Path
	}
	srcReal, _ := filepath.EvalSymlinks(info.Source)
	for id, c := range info.Cells {
		if !c.Present || c.Broken || c.Kind != "dir" {
			continue
		}
		own := realPaths[id]
		if (srcReal != "" && own == srcReal) || len(c.Dependents) > 0 {
			c.IsSource = true
		} else if info.Source != "" {
			c.IsCopy = true
		}
		info.Cells[id] = c
	}
}

func copySkillDir(src, dst string) error {
	var totalBytes int64
	var fileCount int
	return filepath.Walk(src, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		// Never follow symlinks or read FIFOs/devices when copying a skill directory.
		if info.Mode()&os.ModeSymlink != 0 {
			return nil
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if rel == skillOriginFileName || strings.HasPrefix(filepath.ToSlash(rel), skillOriginFileName+"/") {
			if info.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if info.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		fileCount++
		if fileCount > maxSkillFilesPerSkill {
			return fmt.Errorf("skill directory exceeds %d file limit", maxSkillFilesPerSkill)
		}
		in, err := os.Open(p)
		if err != nil {
			return err
		}
		defer in.Close()
		perm := (info.Mode().Perm() & 0o755) | 0o600
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
		if err != nil {
			return err
		}
		n, copyErr := io.Copy(out, io.LimitReader(in, maxSkillUnpackedBytes-totalBytes+1))
		closeErr := out.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
		totalBytes += n
		if totalBytes > maxSkillUnpackedBytes {
			return fmt.Errorf("skill directory exceeds %d MiB size limit", maxSkillUnpackedBytes>>20)
		}
		return nil
	})
}

// EnableSkill links skill `name` into the agent's skills directory, pointing at the existing source.
func EnableSkill(name, agentID string) error {
	if !isValidSkillName(name) {
		return fmt.Errorf("invalid skill name %q", name)
	}
	dir := skillsDirFor(agentID)
	if dir == "" {
		return fmt.Errorf("unsupported agent %q", agentID)
	}
	agentMu.Lock()
	defer agentMu.Unlock()
	_, skills := ScanSkills()
	var info *SkillInfo
	for i := range skills {
		if skills[i].Name == name {
			info = &skills[i]
			break
		}
	}
	if info == nil || info.Source == "" {
		return fmt.Errorf("skill %q not found", name)
	}
	if c := info.Cells[agentID]; c.Present && !c.Broken {
		return nil
	}
	dest := filepath.Join(dir, name)
	if _, err := os.Lstat(dest); err == nil {
		return fmt.Errorf("%w: %s", ErrSkillConflict, dest)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := os.Symlink(info.Source, dest); err != nil {
		// Symlinks may be unavailable (e.g. Windows without privilege): fall back to a copy.
		if cerr := copySkillDir(info.Source, dest); cerr != nil {
			_ = os.RemoveAll(dest)
			return fmt.Errorf("link failed (%v) and copy failed (%v)", err, cerr)
		}
	}
	return nil
}

// DisableSkill removes skill `name` from an agent. Symlinks are simply unlinked. A real folder is only
// removed when confirmRealDir is true, and is moved to ~/.lapwing/skill-backups/ rather than deleted.
func DisableSkill(name, agentID string, confirmRealDir bool) error {
	if !isValidSkillName(name) {
		return fmt.Errorf("invalid skill name %q", name)
	}
	dir := skillsDirFor(agentID)
	if dir == "" {
		return fmt.Errorf("unsupported agent %q", agentID)
	}
	agentMu.Lock()
	defer agentMu.Unlock()
	dest := filepath.Join(dir, name)
	li, err := os.Lstat(dest)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if li.Mode()&os.ModeSymlink != 0 {
		rememberExternalSkillSource(name, dest)
		return os.Remove(dest)
	}
	if !confirmRealDir {
		return ErrSkillIsRealDir
	}
	backupDir := filepath.Join(getGatewayPrivateDir(), "skill-backups")
	if err := os.MkdirAll(backupDir, 0o700); err != nil {
		return err
	}
	bak := filepath.Join(backupDir, fmt.Sprintf("%s-%s-%d", agentID, name, time.Now().UnixNano()))
	if err := os.Rename(dest, bak); err == nil {
		return nil
	}
	if err := copySkillDir(dest, bak); err != nil {
		return err
	}
	return os.RemoveAll(dest)
}

func replaceSymlinkAtomic(linkPath, newTarget string) error {
	tmp := filepath.Join(filepath.Dir(linkPath), fmt.Sprintf(".lapwing-relink-%d", time.Now().UnixNano()))
	if err := os.Symlink(newTarget, tmp); err != nil {
		return err
	}
	if err := os.Rename(tmp, linkPath); err == nil {
		return nil
	} else if runtime.GOOS != "windows" {
		_ = os.Remove(tmp)
		return err
	}
	// Windows does not always allow replacing an existing directory symlink via Rename.
	oldTarget, _ := os.Readlink(linkPath)
	if err := os.Remove(linkPath); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, linkPath); err != nil {
		_ = os.Remove(tmp)
		if oldTarget != "" {
			_ = os.Symlink(oldTarget, linkPath)
		}
		return err
	}
	return nil
}

// AdoptAndDisableSkill moves a real skill folder from an agent's skills directory into
// ~/.lapwing/skills/<name>, atomically redirects any other agent symlinks pointing at it so
// none break, and leaves the skill visible and re-enableable in OpenLapwing.
// If the entry is already a symlink, it records external sources and simply unlinks it.
func AdoptAndDisableSkill(name, agentID string) error {
	if !isValidSkillName(name) {
		return fmt.Errorf("invalid skill name %q", name)
	}
	dir := skillsDirFor(agentID)
	if dir == "" {
		return fmt.Errorf("unsupported agent %q", agentID)
	}
	agentMu.Lock()
	defer agentMu.Unlock()

	dest := filepath.Join(dir, name)
	li, err := os.Lstat(dest)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if li.Mode()&os.ModeSymlink != 0 {
		rememberExternalSkillSource(name, dest)
		return os.Remove(dest)
	}
	if !li.IsDir() || !isValidSkillDir(dest) {
		return fmt.Errorf("skill %q in %s is not a valid skill folder", name, skillAgentName(agentID))
	}

	lwDir := LapwingSkillsDir()
	if lwDir == "" {
		return errors.New("cannot resolve OpenLapwing skills directory")
	}
	lwTarget := filepath.Join(lwDir, name)
	destReal := canonicalPath(dest)
	if sameCanonicalPath(destReal, lwTarget) {
		return fmt.Errorf("%w: %s", ErrSkillConflict, lwTarget)
	}
	if _, err := os.Lstat(lwTarget); err == nil {
		return fmt.Errorf("%w: %s", ErrSkillConflict, lwTarget)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	// Collect all agent symlinks that currently resolve to dest so none are broken by the move.
	type depLink struct {
		path      string
		oldTarget string
	}
	var deps []depLink
	for _, oid := range SupportedSkillAgents() {
		odir := skillsDirFor(oid)
		entries, rerr := os.ReadDir(odir)
		if rerr != nil {
			continue
		}
		for _, e := range entries {
			if oid == agentID && e.Name() == name {
				continue
			}
			link := filepath.Join(odir, e.Name())
			oli, lerr := os.Lstat(link)
			if lerr != nil || oli.Mode()&os.ModeSymlink == 0 {
				continue
			}
			if r, eerr := filepath.EvalSymlinks(link); eerr == nil && sameCanonicalPath(r, destReal) {
				oldTarget, _ := os.Readlink(link)
				deps = append(deps, depLink{path: link, oldTarget: oldTarget})
			}
		}
	}

	if err := os.MkdirAll(lwDir, 0o755); err != nil {
		return err
	}

	redirectDeps := func() error {
		var changed []depLink
		for _, d := range deps {
			if err := replaceSymlinkAtomic(d.path, lwTarget); err != nil {
				for _, prev := range changed {
					if prev.oldTarget != "" {
						_ = replaceSymlinkAtomic(prev.path, prev.oldTarget)
					}
				}
				return err
			}
			changed = append(changed, d)
		}
		return nil
	}

	now := time.Now().Unix()
	if err := os.Rename(dest, lwTarget); err == nil {
		wroteOrigin := false
		if readSkillOrigin(lwTarget) == nil {
			if oerr := writeSkillOrigin(lwTarget, SkillOrigin{
				Type:        "local",
				LocalPath:   dest,
				InstalledAt: now,
				UpdatedAt:   now,
			}); oerr == nil {
				wroteOrigin = true
			}
		}
		if rerr := redirectDeps(); rerr != nil {
			if wroteOrigin {
				_ = os.Remove(filepath.Join(lwTarget, skillOriginFileName))
			}
			_ = os.Rename(lwTarget, dest)
			return fmt.Errorf("failed to update dependent symlinks (%v); original folder restored", rerr)
		}
		return nil
	}

	// Cross-device fallback: copy to staging dir inside ~/.lapwing/skills/, atomically rename into place,
	// redirect dependents, and only then remove the original folder.
	tmp := filepath.Join(lwDir, fmt.Sprintf(".%s.adopt-%d", name, time.Now().UnixNano()))
	if err := copySkillDir(dest, tmp); err != nil {
		_ = os.RemoveAll(tmp)
		return err
	}
	if err := writeSkillOrigin(tmp, SkillOrigin{
		Type:        "local",
		LocalPath:   dest,
		InstalledAt: now,
		UpdatedAt:   now,
	}); err != nil {
		_ = os.RemoveAll(tmp)
		return err
	}
	if err := os.Rename(tmp, lwTarget); err != nil {
		_ = os.RemoveAll(tmp)
		return err
	}
	if rerr := redirectDeps(); rerr != nil {
		_ = os.RemoveAll(lwTarget)
		return fmt.Errorf("failed to update dependent symlinks (%v); original folder preserved", rerr)
	}
	return os.RemoveAll(dest)
}

// RelinkSkill converts a standalone copy (or broken symlink) in an agent's skills directory into a
// symlink pointing at the skill's canonical Source. Real folders are backed up under
// ~/.lapwing/skill-backups/ first, and restored automatically if symlink creation fails.
func RelinkSkill(name, agentID string) error {
	if !isValidSkillName(name) {
		return fmt.Errorf("invalid skill name %q", name)
	}
	dir := skillsDirFor(agentID)
	if dir == "" {
		return fmt.Errorf("unsupported agent %q", agentID)
	}
	agentMu.Lock()
	defer agentMu.Unlock()

	_, skills := ScanSkills()
	var info *SkillInfo
	for i := range skills {
		if skills[i].Name == name {
			info = &skills[i]
			break
		}
	}
	if info == nil || info.Source == "" {
		return fmt.Errorf("skill %q has no valid source folder to link to", name)
	}
	cell := info.Cells[agentID]
	if !cell.Present {
		return fmt.Errorf("skill %q is not present in %s", name, skillAgentName(agentID))
	}
	if cell.Kind == "symlink" && !cell.Broken {
		if r, err := filepath.EvalSymlinks(cell.Path); err == nil {
			if srcReal, serr := filepath.EvalSymlinks(info.Source); serr == nil && r == srcReal {
				return nil
			}
		}
	}
	if cell.Kind == "dir" && cell.IsSource && !cell.IsCopy {
		return fmt.Errorf("skill %q in %s is already the source folder", name, skillAgentName(agentID))
	}

	dest := filepath.Join(dir, name)
	li, err := os.Lstat(dest)
	if err != nil {
		return err
	}
	if li.Mode()&os.ModeSymlink != 0 {
		oldTarget, _ := os.Readlink(dest)
		if err := os.Remove(dest); err != nil {
			return err
		}
		if err := os.Symlink(info.Source, dest); err != nil {
			if oldTarget != "" {
				_ = os.Symlink(oldTarget, dest)
			}
			return fmt.Errorf("failed to create symlink: %w", err)
		}
		return nil
	}

	backupDir := filepath.Join(getGatewayPrivateDir(), "skill-backups")
	if err := os.MkdirAll(backupDir, 0o700); err != nil {
		return err
	}
	bak := filepath.Join(backupDir, fmt.Sprintf("%s-%s-relink-%d", agentID, name, time.Now().UnixNano()))
	moved := false
	if err := os.Rename(dest, bak); err == nil {
		moved = true
	} else {
		if cerr := copySkillDir(dest, bak); cerr != nil {
			return cerr
		}
		if rerr := os.RemoveAll(dest); rerr != nil {
			return rerr
		}
	}
	if err := os.Symlink(info.Source, dest); err != nil {
		// Roll back so the user never loses their working copy if symlinks are unsupported.
		if moved {
			_ = os.Rename(bak, dest)
		} else {
			_ = copySkillDir(bak, dest)
		}
		return fmt.Errorf("symlinks are unavailable on this system (%v); original copy restored", err)
	}
	return nil
}
