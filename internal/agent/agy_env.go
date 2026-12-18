package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

func activeAgyEnvScriptPath() string {
	return filepath.Join(agentManagedCredsDir(), "agy_active_env.sh")
}

// syncAgyEnvScriptFromSettings reads the managed "env" object from agy's settings.json
// and writes a 0600 POSIX shell script exporting those keys (and unsetting inactive managed keys)
// so LaunchTerminal("agy") and users' shells can source it without exposing secrets in argv or history.
func syncAgyEnvScriptFromSettings(settingsBytes []byte) error {
	var m map[string]interface{}
	if len(settingsBytes) == 0 || unmarshalJSONC(settingsBytes, &m) != nil || m == nil {
		return removeFileCrossPlatform(activeAgyEnvScriptPath())
	}
	envMap, _ := m["env"].(map[string]interface{})
	if len(envMap) == 0 {
		return removeFileCrossPlatform(activeAgyEnvScriptPath())
	}
	active := make(map[string]string)
	for _, k := range agyManagedEnvKeys {
		if v := jsonEnvString(envMap, k); v != "" {
			active[k] = v
		}
	}
	if len(active) == 0 {
		return removeFileCrossPlatform(activeAgyEnvScriptPath())
	}
	return writeAgyEnvScript(active)
}

func writeAgyEnvScript(active map[string]string) error {
	var b strings.Builder
	b.WriteString("# Managed by OpenLapwing for Antigravity CLI (agy). Source with: . <path>\n")
	keys := append([]string(nil), agyManagedEnvKeys...)
	sort.Strings(keys)
	for _, k := range keys {
		if v, ok := active[k]; ok && v != "" {
			b.WriteString(fmt.Sprintf("export %s=%s\n", k, posixSingleQuote(v)))
		} else {
			b.WriteString(fmt.Sprintf("unset %s\n", k))
		}
	}
	p := activeAgyEnvScriptPath()
	if err := writeFileAtomic(p, []byte(b.String()), 0600); err != nil {
		return err
	}
	_ = os.Chmod(p, 0600)
	return nil
}

// readAgyManagedEnvFromDisk returns the current managed env map from ~/.gemini/antigravity-cli/settings.json.
func readAgyManagedEnvFromDisk() map[string]string {
	cfgPath := GetAgyConfigPath()
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		return nil
	}
	var m map[string]interface{}
	if unmarshalJSONC(raw, &m) != nil || m == nil {
		return nil
	}
	envMap, _ := m["env"].(map[string]interface{})
	if len(envMap) == 0 {
		return nil
	}
	out := make(map[string]string)
	for _, k := range agyManagedEnvKeys {
		if v := jsonEnvString(envMap, k); v != "" {
			out[k] = v
		}
	}
	return out
}
