package cpamanager

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type CPAConfigParams struct {
	Host                string
	Port                int
	PluginsDir          string
	AuthsDir            string
	ManagementKey       string
	RulesURL            string
	SyncToken           string
	DefaultAllowUnbound bool
	PollIntervalSeconds int
}

// EnsureCPAConfig creates a clean CPA v8 config.yaml if missing, or updates
// server/plugins/observability/management/oauth fields in place while preserving
// comments and all existing user sections (such as api-keys, routing, access).
func EnsureCPAConfig(configPath string, p CPAConfigParams) (created bool, err error) {
	p = normalizeCPAConfigParams(p)

	raw, readErr := os.ReadFile(configPath)
	if readErr != nil && !os.IsNotExist(readErr) {
		return false, fmt.Errorf("read %s: %w", configPath, readErr)
	}

	var output string
	if os.IsNotExist(readErr) || len(strings.TrimSpace(string(raw))) == 0 {
		created = true
		output = renderFreshCPAConfig(p)
	} else {
		lines := splitYAMLLines(string(raw))
		if !hasTopLevelKey(lines, "config-version") {
			lines = append([]string{"config-version: 8"}, lines...)
		}
		lines = upsertNestedScalar(lines, []string{"server", "host"}, yamlQuote(p.Host), true)
		lines = upsertNestedScalar(lines, []string{"server", "port"}, strconv.Itoa(p.Port), true)
		lines = upsertNestedScalar(lines, []string{"server", "commercial-mode"}, "true", false)
		lines = applyPluginsYAML(lines, p)
		lines = upsertNestedScalar(lines, []string{"observability", "usage", "usage-statistics-enabled"}, "true", true)
		lines = upsertNestedScalar(lines, []string{"observability", "usage", "redis-usage-queue-retention-seconds"}, "60", false)
		lines = upsertNestedScalar(lines, []string{"management", "allow-remote"}, "false", false)
		if strings.TrimSpace(p.ManagementKey) != "" {
			lines = upsertNestedScalar(lines, []string{"management", "secret-key"}, yamlQuote(strings.TrimSpace(p.ManagementKey)), false)
		}
		lines = upsertNestedScalar(lines, []string{"management", "disable-control-panel"}, "false", false)
		if strings.TrimSpace(p.AuthsDir) != "" {
			lines = upsertNestedScalar(lines, []string{"oauth", "auth-dir"}, yamlQuote(filepath.Clean(p.AuthsDir)), false)
		}
		output = strings.Join(lines, "\n") + "\n"
	}

	if err := writeFileAtomic(configPath, []byte(output), 0o600); err != nil {
		return created, err
	}
	return created, nil
}

// EnsurePluginConfigInYAML updates only the plugins section of an existing config.yaml
// (or creates a baseline config if none exists yet).
func EnsurePluginConfigInYAML(configPath string, p CPAConfigParams) error {
	p = normalizeCPAConfigParams(p)
	raw, readErr := os.ReadFile(configPath)
	if os.IsNotExist(readErr) || len(strings.TrimSpace(string(raw))) == 0 {
		_, err := EnsureCPAConfig(configPath, p)
		return err
	}
	if readErr != nil {
		return fmt.Errorf("read %s: %w", configPath, readErr)
	}
	lines := splitYAMLLines(string(raw))
	lines = applyPluginsYAML(lines, p)
	return writeFileAtomic(configPath, []byte(strings.Join(lines, "\n")+"\n"), 0o600)
}

func normalizeCPAConfigParams(p CPAConfigParams) CPAConfigParams {
	if strings.TrimSpace(p.Host) == "" {
		p.Host = DefaultHost
	}
	if p.Port <= 0 {
		p.Port = DefaultPort
	}
	if p.PollIntervalSeconds <= 0 {
		p.PollIntervalSeconds = 15
	}
	if strings.TrimSpace(p.RulesURL) == "" {
		p.RulesURL = "http://127.0.0.1:18317/api/internal/router-rules"
	}
	return p
}

func renderFreshCPAConfig(p CPAConfigParams) string {
	var b strings.Builder
	b.WriteString("config-version: 8\n")
	b.WriteString("server:\n")
	fmt.Fprintf(&b, "  host: %s\n", yamlQuote(p.Host))
	fmt.Fprintf(&b, "  port: %d\n", p.Port)
	b.WriteString("  commercial-mode: true\n")
	b.WriteString("plugins:\n")
	b.WriteString("  enabled: true\n")
	if strings.TrimSpace(p.PluginsDir) != "" {
		fmt.Fprintf(&b, "  dir: %s\n", yamlQuote(filepath.Clean(p.PluginsDir)))
	}
	b.WriteString("  configs:\n")
	fmt.Fprintf(&b, "    %s:\n", RouterPluginName)
	b.WriteString("      enabled: true\n")
	fmt.Fprintf(&b, "      rules_url: %s\n", yamlQuote(p.RulesURL))
	if strings.TrimSpace(p.SyncToken) != "" {
		fmt.Fprintf(&b, "      sync_token: %s\n", yamlQuote(strings.TrimSpace(p.SyncToken)))
	}
	fmt.Fprintf(&b, "      poll_interval_seconds: %d\n", p.PollIntervalSeconds)
	fmt.Fprintf(&b, "      default_allow_unbound: %t\n", p.DefaultAllowUnbound)
	b.WriteString("      delegate_builtin: \"round-robin\"\n")
	b.WriteString("observability:\n")
	b.WriteString("  usage:\n")
	b.WriteString("    usage-statistics-enabled: true\n")
	b.WriteString("    redis-usage-queue-retention-seconds: 60\n")
	b.WriteString("management:\n")
	b.WriteString("  allow-remote: false\n")
	if strings.TrimSpace(p.ManagementKey) != "" {
		fmt.Fprintf(&b, "  secret-key: %s\n", yamlQuote(strings.TrimSpace(p.ManagementKey)))
	}
	b.WriteString("  disable-control-panel: false\n")
	if strings.TrimSpace(p.AuthsDir) != "" {
		b.WriteString("oauth:\n")
		fmt.Fprintf(&b, "  auth-dir: %s\n", yamlQuote(filepath.Clean(p.AuthsDir)))
	}
	return b.String()
}

func applyPluginsYAML(lines []string, p CPAConfigParams) []string {
	lines = upsertNestedScalar(lines, []string{"plugins", "enabled"}, "true", true)
	if strings.TrimSpace(p.PluginsDir) != "" {
		lines = upsertNestedScalar(lines, []string{"plugins", "dir"}, yamlQuote(filepath.Clean(p.PluginsDir)), true)
	}
	lines = upsertNestedScalar(lines, []string{"plugins", "configs", RouterPluginName, "enabled"}, "true", true)
	lines = upsertNestedScalar(lines, []string{"plugins", "configs", RouterPluginName, "rules_url"}, yamlQuote(p.RulesURL), true)
	if strings.TrimSpace(p.SyncToken) != "" {
		lines = upsertNestedScalar(lines, []string{"plugins", "configs", RouterPluginName, "sync_token"}, yamlQuote(strings.TrimSpace(p.SyncToken)), true)
	}
	lines = upsertNestedScalar(lines, []string{"plugins", "configs", RouterPluginName, "poll_interval_seconds"}, strconv.Itoa(p.PollIntervalSeconds), true)
	lines = upsertNestedScalar(lines, []string{"plugins", "configs", RouterPluginName, "default_allow_unbound"}, strconv.FormatBool(p.DefaultAllowUnbound), true)
	lines = upsertNestedScalar(lines, []string{"plugins", "configs", RouterPluginName, "delegate_builtin"}, `"round-robin"`, false)
	return lines
}

// ReadHostPortFromConfig extracts server.host and server.port (or legacy top-level host/port) from config.yaml.
func ReadHostPortFromConfig(configPath string) (host string, port int, ok bool) {
	raw, err := os.ReadFile(configPath)
	if err != nil {
		return "", 0, false
	}
	lines := splitYAMLLines(string(raw))
	if v, found := readNestedScalar(lines, []string{"server", "host"}); found {
		host = unquoteYAML(v)
	} else if v, found := readNestedScalar(lines, []string{"host"}); found {
		host = unquoteYAML(v)
	}
	if v, found := readNestedScalar(lines, []string{"server", "port"}); found {
		if n, err := strconv.Atoi(unquoteYAML(v)); err == nil && n > 0 {
			port = n
		}
	} else if v, found := readNestedScalar(lines, []string{"port"}); found {
		if n, err := strconv.Atoi(unquoteYAML(v)); err == nil && n > 0 {
			port = n
		}
	}
	return host, port, host != "" || port > 0
}

func splitYAMLLines(text string) []string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.TrimRight(text, "\n")
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

func yamlQuote(s string) string {
	return strconv.Quote(s)
}

func unquoteYAML(s string) string {
	s = strings.TrimSpace(s)
	if idx := strings.Index(s, " #"); idx >= 0 && !strings.HasPrefix(s, `"`) && !strings.HasPrefix(s, `'`) {
		s = strings.TrimSpace(s[:idx])
	}
	if len(s) >= 2 {
		if (s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'') {
			if unq, err := strconv.Unquote(s); err == nil {
				return unq
			}
			return s[1 : len(s)-1]
		}
	}
	return s
}

func lineIndent(line string) int {
	n := 0
	for n < len(line) && line[n] == ' ' {
		n++
	}
	return n
}

func parseYAMLKeyValue(line string) (indent int, key string, val string, ok bool) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "-") {
		return 0, "", "", false
	}
	indent = lineIndent(line)
	colon := strings.IndexByte(trimmed, ':')
	if colon <= 0 {
		return 0, "", "", false
	}
	key = strings.TrimSpace(trimmed[:colon])
	val = strings.TrimSpace(trimmed[colon+1:])
	return indent, key, val, key != ""
}

func hasTopLevelKey(lines []string, target string) bool {
	_, found := readNestedScalar(lines, []string{target})
	return found
}

// findBlockRange finds a key at the expected indentation within lines[start:end].
// Returns (keyLineIdx, blockEndIdx, found).
func findBlockRange(lines []string, start, end, expectedIndent int, key string) (int, int, bool) {
	for i := start; i < end; i++ {
		indent, k, _, ok := parseYAMLKeyValue(lines[i])
		if !ok {
			continue
		}
		if indent < expectedIndent {
			return -1, -1, false
		}
		if indent == expectedIndent && k == key {
			blockEnd := i + 1
			for blockEnd < end {
				trimmed := strings.TrimSpace(lines[blockEnd])
				if trimmed == "" || strings.HasPrefix(trimmed, "#") {
					blockEnd++
					continue
				}
				if lineIndent(lines[blockEnd]) <= expectedIndent {
					break
				}
				blockEnd++
			}
			// Trim trailing blank lines out of the block so insertions stay neat.
			for blockEnd > i+1 && strings.TrimSpace(lines[blockEnd-1]) == "" {
				blockEnd--
			}
			return i, blockEnd, true
		}
	}
	return -1, -1, false
}

func readNestedScalar(lines []string, path []string) (string, bool) {
	start, end, indent := 0, len(lines), 0
	for idx, key := range path {
		keyLine, blockEnd, found := findBlockRange(lines, start, end, indent, key)
		if !found {
			return "", false
		}
		if idx == len(path)-1 {
			_, _, val, ok := parseYAMLKeyValue(lines[keyLine])
			return val, ok
		}
		start = keyLine + 1
		end = blockEnd
		indent += 2
	}
	return "", false
}

func upsertNestedScalar(lines []string, path []string, renderedValue string, overwrite bool) []string {
	start, end, indent := 0, len(lines), 0
	for idx, key := range path {
		isLeaf := idx == len(path)-1
		keyLine, blockEnd, found := findBlockRange(lines, start, end, indent, key)
		if found {
			if isLeaf {
				_, _, existingVal, _ := parseYAMLKeyValue(lines[keyLine])
				if overwrite || unquoteYAML(existingVal) == "" {
					lines[keyLine] = strings.Repeat(" ", indent) + key + ": " + renderedValue
				}
				return lines
			}
			start = keyLine + 1
			end = blockEnd
			indent += 2
			continue
		}

		// Missing intermediate or leaf node: insert remaining path at `end`.
		insert := make([]string, 0, len(path)-idx)
		curIndent := indent
		for j := idx; j < len(path); j++ {
			prefix := strings.Repeat(" ", curIndent)
			if j == len(path)-1 {
				insert = append(insert, prefix+path[j]+": "+renderedValue)
			} else {
				insert = append(insert, prefix+path[j]+":")
			}
			curIndent += 2
		}
		result := make([]string, 0, len(lines)+len(insert))
		result = append(result, lines[:end]...)
		result = append(result, insert...)
		result = append(result, lines[end:]...)
		return result
	}
	return lines
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmpPath := path + ".tmp"
	if err := os.WriteFile(tmpPath, data, perm); err != nil {
		return fmt.Errorf("write %s: %w", tmpPath, err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("commit %s: %w", path, err)
	}
	return nil
}
