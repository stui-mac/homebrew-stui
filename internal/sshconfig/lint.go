package sshconfig

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/kevinburke/ssh_config"
)

// LintFile inspects an SSH config file for Apple SSH compatibility issues.
func LintFile(path string) ([]ValidationWarning, error) {
	if path == "" {
		path = DefaultConfigPath()
	} else {
		var err error
		path, err = ExpandPath(path)
		if err != nil {
			return nil, err
		}
	}

	content, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read ssh config for linting at %q: %w", path, err)
	}

	return LintContent(string(content), path), nil
}

// LintConfig inspects a parsed Config for Apple SSH compatibility issues.
func LintConfig(cfg *ssh_config.Config) []ValidationWarning {
	if cfg == nil {
		return nil
	}
	return LintContent(cfg.String(), "")
}

// LintContent scans raw SSH config text for Apple-specific directives like UseKeychain
// and checks if they are guarded by a preceding IgnoreUnknown directive.
func LintContent(content string, filename string) []ValidationWarning {
	var warnings []ValidationWarning
	ignoredOptions := make(map[string]bool)

	scanner := bufio.NewScanner(strings.NewReader(content))
	lineNum := 0

	for scanner.Scan() {
		lineNum++
		line := strings.TrimSpace(scanner.Text())

		// Skip comments and empty lines
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		// Split line into directive and arguments
		// Directives can be key-value pairs separated by whitespace or '='
		directive, value := parseDirectiveLine(line)
		if directive == "" {
			continue
		}

		// Check for IgnoreUnknown directives
		if strings.EqualFold(directive, "IgnoreUnknown") {
			tokens := splitOptions(value)
			for _, token := range tokens {
				ignoredOptions[strings.ToLower(token)] = true
			}
			continue
		}

		// Check for UseKeychain directive
		if strings.EqualFold(directive, "UseKeychain") {
			if !isIgnored(ignoredOptions, "UseKeychain") {
				warnings = append(warnings, ValidationWarning{
					File:      filename,
					Line:      lineNum,
					Directive: "UseKeychain",
					Message:   "Apple-specific directive 'UseKeychain' detected without a preceding 'IgnoreUnknown UseKeychain'.",
					Advice:    "Add 'IgnoreUnknown UseKeychain' near the top of your SSH config to prevent upstream OpenSSH from failing on startup.",
				})
			}
		}

		// Check for an empty StuiRestore directive (nothing to run on revive)
		if strings.EqualFold(directive, RestoreDirective) && strings.TrimSpace(value) == "" {
			warnings = append(warnings, ValidationWarning{
				File:      filename,
				Line:      lineNum,
				Directive: RestoreDirective,
				Message:   "StuiRestore directive has no command.",
				Advice:    "Provide a non-interactive command to run after an automatic reconnect, or remove the directive.",
			})
		}

		// Check for Include of macOS system config /etc/ssh/ssh_config
		if strings.EqualFold(directive, "Include") && strings.Contains(value, "/etc/ssh/ssh_config") {
			warnings = append(warnings, ValidationWarning{
				File:      filename,
				Line:      lineNum,
				Directive: "Include",
				Message:   "System SSH config '/etc/ssh/ssh_config' included; bundled OpenSSH uses isolated default config location.",
				Advice:    "Ensure macOS-specific directives are guarded with 'IgnoreUnknown' if inheriting system configs.",
			})
		}
	}

	return warnings
}

// parseDirectiveLine extracts the directive name and value from a config line.
func parseDirectiveLine(line string) (string, string) {
	// Remove trailing inline comments
	if idx := strings.Index(line, "#"); idx != -1 {
		line = strings.TrimSpace(line[:idx])
	}
	if line == "" {
		return "", ""
	}

	var directive, value string
	if idx := strings.Index(line, "="); idx != -1 {
		directive = strings.TrimSpace(line[:idx])
		value = strings.TrimSpace(line[idx+1:])
	} else {
		parts := strings.Fields(line)
		if len(parts) > 0 {
			directive = parts[0]
			if len(parts) > 1 {
				value = strings.TrimSpace(strings.Join(parts[1:], " "))
			}
		}
	}

	return directive, value
}

// splitOptions parses comma- or whitespace-separated option lists.
func splitOptions(val string) []string {
	var options []string
	clean := strings.ReplaceAll(val, ",", " ")
	for _, field := range strings.Fields(clean) {
		field = strings.TrimSpace(field)
		if field != "" {
			options = append(options, field)
		}
	}
	return options
}

// isIgnored checks if the given directive matches any IgnoreUnknown pattern.
func isIgnored(ignored map[string]bool, directive string) bool {
	dirLower := strings.ToLower(directive)
	if ignored["*"] || ignored[dirLower] {
		return true
	}
	for pattern := range ignored {
		if matched, _ := filepath.Match(pattern, dirLower); matched {
			return true
		}
	}
	return false
}
