package bundle

import (
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// RequiredBinaries lists the OpenSSH client binaries expected in bin/
var RequiredBinaries = []string{
	"ssh",
	"ssh-keygen",
	"ssh-add",
	"ssh-agent",
	"sftp",
}

// RequiredHelpers lists the helper binaries expected in libexec/
var RequiredHelpers = []string{
	"ssh-sk-helper",
	"sftp-server",
}

// RequiredLicenses lists the license files expected in share/licenses/
var RequiredLicenses = []string{
	"OpenSSH-LICENCE",
	"OpenSSL-LICENSE",
	"libfido2-LICENSE",
	"libcbor-LICENSE",
	"zlib-LICENSE",
}

// Bundle represents an OpenSSH distribution bundle directory.
type Bundle struct {
	rootDir string
}

// New creates a Bundle pointing to the specified root directory.
func New(rootDir string) *Bundle {
	abs, err := filepath.Abs(rootDir)
	if err != nil {
		abs = filepath.Clean(rootDir)
	}
	return &Bundle{rootDir: abs}
}

// Find locates the OpenSSH bundle using standard search locations:
// 1. STUI_HOME environment variable
// 2. Relative to the executable (e.g. <exe_dir>/openssh, <exe_dir>/../libexec/openssh, <exe_dir>/../Resources/openssh)
// 3. Current working directory fallbacks for development (e.g. ./build/openssh)
// 4. System OpenSSH (e.g. Homebrew's keg-only openssh or macOS /usr/bin)
func Find() (*Bundle, error) {
	// 1. STUI_HOME override
	if stuiHome := os.Getenv("STUI_HOME"); stuiHome != "" {
		candidates := []string{
			stuiHome,
			filepath.Join(stuiHome, "openssh"),
			filepath.Join(stuiHome, "libexec", "openssh"),
			filepath.Join(stuiHome, "build", "openssh"),
		}
		for _, c := range candidates {
			b := New(c)
			if err := b.Validate(); err == nil {
				log.Printf("[bundle] Located valid OpenSSH bundle via STUI_HOME at %s", b.Root())
				return b, nil
			}
		}
		return nil, fmt.Errorf("STUI_HOME is set to %q but no valid OpenSSH bundle found there", stuiHome)
	}

	// 2. Relative to executable (checking both direct path and symlink target)
	if exe, err := os.Executable(); err == nil {
		exeDirs := []string{filepath.Dir(exe)}
		if realExe, err := filepath.EvalSymlinks(exe); err == nil {
			realDir := filepath.Dir(realExe)
			if realDir != exeDirs[0] {
				exeDirs = append(exeDirs, realDir)
			}
		}

		for _, exeDir := range exeDirs {
			candidates := []string{
				filepath.Join(exeDir, "openssh"),
				filepath.Join(exeDir, "..", "openssh"),
				filepath.Join(exeDir, "..", "libexec", "openssh"),
				filepath.Join(exeDir, "..", "libexec", "stui", "openssh"),
				filepath.Join(exeDir, "..", "libexec"),
				filepath.Join(exeDir, "libexec", "openssh"),
				filepath.Join(exeDir, "..", "share", "stui", "openssh"),
				filepath.Join(exeDir, "..", "share", "openssh"),
				filepath.Join(exeDir, "..", "Resources", "openssh"),
				filepath.Join(exeDir, "..", "build", "openssh"),
			}
			for _, c := range candidates {
				b := New(c)
				if err := b.Validate(); err == nil {
					log.Printf("[bundle] Located valid OpenSSH bundle relative to executable at %s", b.Root())
					return b, nil
				}
			}
		}
	}

	// 3. Working directory candidates
	cwdCandidates := []string{
		"build/openssh",
		"../build/openssh",
		"../../build/openssh",
	}
	for _, c := range cwdCandidates {
		b := New(c)
		if err := b.Validate(); err == nil {
			log.Printf("[bundle] Located valid OpenSSH bundle in working directory at %s", b.Root())
			return b, nil
		}
	}

	// 4. System OpenSSH installations (e.g. Homebrew's keg-only openssh or
	// the macOS built-in ssh in /usr). These don't ship the full bundle
	// layout (helpers/licenses), so they get a relaxed check.
	systemCandidates := []string{
		"/opt/homebrew/opt/openssh",
		"/usr/local/opt/openssh",
		"/usr",
	}
	for _, c := range systemCandidates {
		b := New(c)
		if err := b.ValidateSystem(); err == nil {
			log.Printf("[bundle] Located system OpenSSH at %s", b.Root())
			return b, nil
		}
	}

	return nil, fmt.Errorf("could not locate bundled or system OpenSSH (set STUI_HOME to override)")
}

// Root returns the bundle's root directory path.
func (b *Bundle) Root() string {
	return b.rootDir
}

// BinDir returns the path to the bin directory in the bundle.
func (b *Bundle) BinDir() string {
	return filepath.Join(b.rootDir, "bin")
}

// BinaryPath returns the absolute path to a client binary in bin/ (or rootDir directly).
func (b *Bundle) BinaryPath(name string) (string, error) {
	// 1. Check <rootDir>/bin/<name>
	p1 := filepath.Join(b.rootDir, "bin", name)
	if fi, err := os.Stat(p1); err == nil && !fi.IsDir() {
		return p1, nil
	}
	// 2. Check <rootDir>/<name>
	p2 := filepath.Join(b.rootDir, name)
	if fi, err := os.Stat(p2); err == nil && !fi.IsDir() {
		return p2, nil
	}
	return "", fmt.Errorf("binary %q not found in bundle: %s", name, p1)
}

// HelperPath returns the absolute path to a helper binary in libexec/ (or rootDir/libexec or rootDir).
func (b *Bundle) HelperPath(name string) (string, error) {
	// 1. Check <rootDir>/libexec/<name>
	p1 := filepath.Join(b.rootDir, "libexec", name)
	if fi, err := os.Stat(p1); err == nil && !fi.IsDir() {
		return p1, nil
	}
	// 2. Check <rootDir>/../libexec/<name>
	p2 := filepath.Join(b.rootDir, "..", "libexec", name)
	if fi, err := os.Stat(p2); err == nil && !fi.IsDir() {
		return p2, nil
	}
	// 3. Check <rootDir>/<name>
	p3 := filepath.Join(b.rootDir, name)
	if fi, err := os.Stat(p3); err == nil && !fi.IsDir() {
		return p3, nil
	}
	return "", fmt.Errorf("helper %q not found in bundle: %s", name, p1)
}

// SKHelperPath returns the path to libexec/ssh-sk-helper.
func (b *Bundle) SKHelperPath() (string, error) {
	return b.HelperPath("ssh-sk-helper")
}

// Env returns the environment variables with SSH_SK_HELPER set and the bundle's bin/ prepended to PATH.
// If baseEnv is not provided, os.Environ() is used.
func (b *Bundle) Env(baseEnv ...[]string) ([]string, error) {
	skHelper, _ := b.SKHelperPath()

	var base []string
	if len(baseEnv) > 0 && baseEnv[0] != nil {
		base = baseEnv[0]
	} else {
		base = os.Environ()
	}

	binDir := b.BinDir()
	if fi, err := os.Stat(binDir); err != nil || !fi.IsDir() {
		binDir = b.rootDir
	}

	res := make([]string, 0, len(base)+2)
	pathFound := false
	for _, e := range base {
		if strings.HasPrefix(e, "SSH_SK_HELPER=") {
			continue
		}
		if strings.HasPrefix(e, "PATH=") {
			pathFound = true
			oldPath := strings.TrimPrefix(e, "PATH=")
			res = append(res, "PATH="+binDir+string(os.PathListSeparator)+oldPath)
			continue
		}
		res = append(res, e)
	}
	if !pathFound {
		res = append(res, "PATH="+binDir)
	}
	if skHelper != "" {
		res = append(res, "SSH_SK_HELPER="+skHelper)
	}
	return res, nil
}

// Command creates an *exec.Cmd configured with the bundled binary and SSH_SK_HELPER.
func (b *Bundle) Command(name string, args ...string) (*exec.Cmd, error) {
	binPath, err := b.BinaryPath(name)
	if err != nil {
		return nil, err
	}

	cmd := exec.Command(binPath, args...)
	env, err := b.Env()
	if err != nil {
		return nil, err
	}
	cmd.Env = env
	return cmd, nil
}

// LicensePath returns the path to a license file in share/licenses/
func (b *Bundle) LicensePath(name string) (string, error) {
	p := filepath.Join(b.rootDir, "share", "licenses", name)
	if fi, err := os.Stat(p); err != nil || fi.IsDir() {
		return "", fmt.Errorf("license %q not found in bundle: %s", name, p)
	}
	return p, nil
}

// ValidateSystem checks that a directory looks like a system OpenSSH
// installation: the required client binaries must exist under bin/ (or the
// root itself). Helpers and license files are optional, since Homebrew and
// macOS system OpenSSH don't follow the full bundle layout.
func (b *Bundle) ValidateSystem() error {
	for _, bin := range RequiredBinaries {
		p1 := filepath.Join(b.rootDir, "bin", bin)
		if fi, err := os.Stat(p1); err == nil && !fi.IsDir() {
			continue
		}
		p2 := filepath.Join(b.rootDir, bin)
		if fi, err := os.Stat(p2); err == nil && !fi.IsDir() {
			continue
		}
		return fmt.Errorf("missing required binary %s under %s", bin, b.rootDir)
	}
	return nil
}

// Validate checks that all required binaries, helpers, and licenses exist in the bundle.
func (b *Bundle) Validate() error {
	for _, bin := range RequiredBinaries {
		p := filepath.Join(b.rootDir, "bin", bin)
		if fi, err := os.Stat(p); err != nil || fi.IsDir() {
			return fmt.Errorf("missing required binary %s at %s", bin, p)
		}
	}
	for _, helper := range RequiredHelpers {
		p := filepath.Join(b.rootDir, "libexec", helper)
		if fi, err := os.Stat(p); err != nil || fi.IsDir() {
			return fmt.Errorf("missing required helper %s at %s", helper, p)
		}
	}
	for _, lic := range RequiredLicenses {
		p := filepath.Join(b.rootDir, "share", "licenses", lic)
		if fi, err := os.Stat(p); err != nil || fi.IsDir() {
			return fmt.Errorf("missing required license %s at %s", lic, p)
		}
	}
	return nil
}
