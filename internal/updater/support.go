package updater

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// Unsupported reason constants exposed to UI and CLI callers.
const (
	ReasonCLIMode         = "cli_mode"
	ReasonDevBuild        = "dev"
	ReasonDocker          = "docker"
	ReasonReadOnlyVolume  = "read_only_volume"
	ReasonPackageManager  = "package_manager"
	ReasonPermission      = "permission"
	ReasonUnsupportedArch = "unsupported_arch"
	ReasonNotBundle       = "not_app_bundle"
)

// SupportInfo describes whether the running OpenLapwing binary can safely update itself in place.
type SupportInfo struct {
	Supported  bool   `json:"supported"`
	Reason     string `json:"reason,omitempty"`
	Detail     string `json:"detail,omitempty"`
	TargetPath string `json:"-"`
	IsBundle   bool   `json:"-"`
}

// DetectOptions controls how self-update eligibility is inspected.
type DetectOptions struct {
	AppMode        string // "desktop" or "cli"
	AllowCLIWebUI  bool   // false for Web UI (forbids CLI web self-update); true for `lapwing upgrade`
	CurrentVersion string
	AllowDev       bool   // true in tests or when LAPWING_ALLOW_DEV_UPDATE=1
	ExecutablePath string // optional override for testing
	GOOS           string // optional override for testing
	GOARCH         string // optional override for testing
	RootFS         string // optional override for Linux dpkg/docker checks in tests
}

// ExpectedAssetName returns the release asset filename for in-place self-updating
// the given mode/OS/arch combination, or empty string if no self-update artifact exists.
func ExpectedAssetName(appMode, goos, goarch string) string {
	mode := strings.ToLower(strings.TrimSpace(appMode))
	if mode == "" {
		mode = "cli"
	}
	if mode == "desktop" {
		switch goos {
		case "darwin":
			if goarch == "arm64" || goarch == "amd64" {
				return "openlapwing-desktop-macos.zip"
			}
		case "windows":
			if goarch == "amd64" {
				return "openlapwing-desktop-windows-x64.exe"
			}
		case "linux":
			// Linux desktop ships as .deb (managed by dpkg); no bare self-update binary is published.
			return ""
		}
		return ""
	}
	// CLI headless binary
	switch goos {
	case "darwin":
		if goarch == "arm64" || goarch == "amd64" {
			return "openlapwing-cli-macos"
		}
	case "linux":
		if goarch == "amd64" {
			return "openlapwing-cli-linux-x64"
		}
	case "windows":
		if goarch == "amd64" {
			return "openlapwing-cli-windows-x64.exe"
		}
	}
	return ""
}

// DetectSupport inspects the current process environment and determines whether
// in-place self-updating is safe and supported.
func DetectSupport(opts DetectOptions) SupportInfo {
	goos := opts.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	goarch := opts.GOARCH
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	mode := strings.ToLower(strings.TrimSpace(opts.AppMode))
	if mode == "" {
		mode = "cli"
	}

	if mode == "cli" && !opts.AllowCLIWebUI {
		return SupportInfo{Supported: false, Reason: ReasonCLIMode}
	}

	allowDev := opts.AllowDev || isTruthyEnv("LAPWING_ALLOW_DEV_UPDATE")
	if !allowDev && isDevVersion(opts.CurrentVersion) {
		return SupportInfo{Supported: false, Reason: ReasonDevBuild}
	}

	exePath := strings.TrimSpace(opts.ExecutablePath)
	if exePath == "" {
		var err error
		exePath, err = ResolveExecutable()
		if err != nil {
			return SupportInfo{Supported: false, Reason: ReasonPermission, Detail: err.Error()}
		}
	}
	if !allowDev && isGoRunTempBinary(exePath) {
		return SupportInfo{Supported: false, Reason: ReasonDevBuild}
	}

	rootFS := opts.RootFS
	if rootFS == "" {
		rootFS = "/"
	}

	if goos == "linux" && isRunningInDocker(rootFS) {
		return SupportInfo{Supported: false, Reason: ReasonDocker}
	}

	if pkgMgr := detectPackageManager(rootFS, goos, exePath); pkgMgr != "" {
		return SupportInfo{Supported: false, Reason: ReasonPackageManager, Detail: pkgMgr}
	}

	// Linux desktop ships via .deb or AppImage; report accurately instead of always claiming .deb.
	if mode == "desktop" && goos == "linux" {
		if strings.TrimSpace(os.Getenv("APPIMAGE")) != "" {
			return SupportInfo{Supported: false, Reason: ReasonPackageManager, Detail: "AppImage"}
		}
		return SupportInfo{Supported: false, Reason: ReasonPackageManager, Detail: "deb"}
	}

	if ExpectedAssetName(mode, goos, goarch) == "" {
		return SupportInfo{
			Supported: false,
			Reason:    ReasonUnsupportedArch,
			Detail:    goos + "/" + goarch,
		}
	}

	targetPath := exePath
	isBundle := false

	if goos == "darwin" && mode == "desktop" {
		bundle := ResolveMacAppBundle(exePath)
		if bundle == "" {
			return SupportInfo{
				Supported: false,
				Reason:    ReasonNotBundle,
				Detail:    exePath,
			}
		}
		targetPath = bundle
		isBundle = true
		if isMacReadOnlyLocation(bundle) {
			return SupportInfo{
				Supported: false,
				Reason:    ReasonReadOnlyVolume,
				Detail:    bundle,
			}
		}
	}

	parentDir := filepath.Dir(targetPath)
	if !isDirWritable(parentDir) {
		return SupportInfo{
			Supported: false,
			Reason:    ReasonPermission,
			Detail:    parentDir,
		}
	}

	return SupportInfo{
		Supported:  true,
		TargetPath: targetPath,
		IsBundle:   isBundle,
	}
}

// ResolveExecutable returns the running executable's path with symlinks resolved when possible.
func ResolveExecutable() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil && resolved != "" {
		return resolved, nil
	}
	return exe, nil
}

// ResolveMacAppBundle returns the enclosing .app directory when exePath lives at
// <something>.app/Contents/MacOS/<binary>, or empty string otherwise.
func ResolveMacAppBundle(exePath string) string {
	clean := filepath.Clean(exePath)
	macOSDir := filepath.Dir(clean)
	if filepath.Base(macOSDir) != "MacOS" {
		return ""
	}
	contentsDir := filepath.Dir(macOSDir)
	if filepath.Base(contentsDir) != "Contents" {
		return ""
	}
	bundleDir := filepath.Dir(contentsDir)
	if !strings.HasSuffix(strings.ToLower(bundleDir), ".app") {
		return ""
	}
	return bundleDir
}

func isDevVersion(v string) bool {
	s := strings.ToLower(strings.TrimSpace(v))
	if s == "" || s == "dev" {
		return true
	}
	return strings.Contains(s, "-dev") || strings.Contains(s, "-nightly")
}

func isGoRunTempBinary(exePath string) bool {
	slashed := filepath.ToSlash(strings.ToLower(exePath))
	return strings.Contains(slashed, "/go-build") || strings.Contains(slashed, "\\go-build")
}

func isTruthyEnv(name string) bool {
	v := strings.TrimSpace(os.Getenv(name))
	return v == "1" || strings.EqualFold(v, "true") || strings.EqualFold(v, "yes")
}

func isRunningInDocker(rootFS string) bool {
	if _, err := os.Stat(filepath.Join(rootFS, ".dockerenv")); err == nil {
		return true
	}
	if _, err := os.Stat(filepath.Join(rootFS, "run", ".containerenv")); err == nil {
		return true
	}
	return false
}

func isMacReadOnlyLocation(bundlePath string) bool {
	slashed := filepath.ToSlash(bundlePath)
	if strings.HasPrefix(slashed, "/Volumes/") || strings.Contains(slashed, "/AppTranslocation/") {
		return true
	}
	return isReadOnlyVolume(bundlePath)
}

func detectPackageManager(rootFS, goos, exePath string) string {
	slashed := filepath.ToSlash(exePath)
	lower := strings.ToLower(slashed)

	if strings.Contains(slashed, "/Cellar/") || strings.Contains(slashed, "/Caskroom/") {
		return "homebrew"
	}
	if strings.HasPrefix(slashed, "/nix/store/") {
		return "nix"
	}

	if goos == "windows" {
		if strings.Contains(lower, "/scoop/apps/") || strings.Contains(lower, "/scoop/shims/") {
			return "scoop"
		}
		if strings.Contains(lower, "/windowsapps/") {
			return "msstore"
		}
		if strings.Contains(lower, "/microsoft/winget/packages/") {
			return "winget"
		}
		return ""
	}

	if goos == "linux" {
		if strings.TrimSpace(os.Getenv("APPIMAGE")) != "" {
			return ""
		}
		if pkg := detectDpkgOwner(rootFS, slashed); pkg != "" {
			return "dpkg"
		}
		if rootFS == "/" && isSystemLinuxPath(slashed) {
			if out, err := exec.Command("rpm", "-qf", "--queryformat", "%{NAME}", exePath).Output(); err == nil {
				name := strings.TrimSpace(string(out))
				if name != "" && !strings.Contains(name, " ") {
					return "rpm"
				}
			}
		}
	}

	return ""
}

func isSystemLinuxPath(slashed string) bool {
	return strings.HasPrefix(slashed, "/usr/") || strings.HasPrefix(slashed, "/bin/") || strings.HasPrefix(slashed, "/sbin/") || strings.HasPrefix(slashed, "/opt/")
}

// detectDpkgOwner checks dpkg's installed file lists without spawning dpkg.
func detectDpkgOwner(rootFS, targetPath string) string {
	infoDir := filepath.Join(rootFS, "var", "lib", "dpkg", "info")
	entries, err := os.ReadDir(infoDir)
	if err != nil {
		return ""
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".list") {
			continue
		}
		// Fast filter: only scan lists plausibly related to lapwing unless exact match needed.
		lowerName := strings.ToLower(entry.Name())
		if !strings.Contains(lowerName, "lapwing") {
			continue
		}
		if fileContainsLine(filepath.Join(infoDir, entry.Name()), targetPath) {
			return strings.TrimSuffix(entry.Name(), ".list")
		}
	}
	return ""
}

func fileContainsLine(path, want string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if strings.TrimSpace(sc.Text()) == want {
			return true
		}
	}
	return false
}

func isDirWritable(dir string) bool {
	f, err := os.CreateTemp(dir, ".lapwing-write-check-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true
}
