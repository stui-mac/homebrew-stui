package sshkey

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/pem"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"stui/internal/auth/memzero"
	"stui/internal/bundle"
	"stui/internal/clipboard"
)

// SSHKey represents a discovered or managed SSH key and identity.
type SSHKey struct {
	// Path is the filesystem path to the private key (or public key if private is missing).
	Path string `json:"path"`

	// PubPath is the filesystem path to the .pub file.
	PubPath string `json:"pub_path"`

	// Type is the OpenSSH key algorithm name (e.g., "ssh-ed25519", "ssh-rsa", "sk-ssh-ed25519@openssh.com").
	Type string `json:"type"`

	// ShortType is a clean human-readable name (e.g., "ED25519", "RSA", "ECDSA", "ED25519-SK", "ECDSA-SK").
	ShortType string `json:"short_type"`

	// Bits is the key size in bits (for RSA/ECDSA).
	Bits int `json:"bits,omitempty"`

	// Fingerprint is the SHA256 fingerprint in standard OpenSSH format ("SHA256:xxxx...").
	Fingerprint string `json:"fingerprint"`

	// Comment is the key comment or identity label (e.g., "user@example.com").
	Comment string `json:"comment,omitempty"`

	// PublicKey is the raw single-line OpenSSH authorized_keys / public key string.
	PublicKey string `json:"public_key"`

	// HasPrivate indicates whether the private key exists on disk.
	HasPrivate bool `json:"has_private"`

	// InAgent indicates whether this key is currently loaded in the SSH authentication agent.
	InAgent bool `json:"in_agent"`

	// IsFIDO indicates whether this is a FIDO2 / U2F hardware security key (e.g. YubiKey).
	IsFIDO bool `json:"is_fido"`

	// ModTime is the last modification time of the key file.
	ModTime time.Time `json:"mod_time,omitempty"`
}

// KeyGenOptions specifies parameters for generating a new SSH key.
type KeyGenOptions struct {
	// Type specifies the key algorithm: "ed25519", "rsa", "ecdsa", "ed25519-sk", "ecdsa-sk".
	Type string

	// Bits specifies RSA key size (e.g., 2048, 3072, 4096) or ECDSA curve size (256, 384, 521).
	Bits int

	// Comment specifies the key comment or identity email.
	Comment string

	// Filename specifies the base output filename or full path (e.g. "id_ed25519_github" or "~/.ssh/id_ed25519_github").
	Filename string

	// Passphrase specifies an optional passphrase for encrypting the private key.
	Passphrase string

	// KeyDir specifies the destination directory (defaults to ~/.ssh).
	KeyDir string

	// Resident indicates whether to create a resident key on FIDO2/YubiKey (-O resident).
	Resident bool

	// VerifyRequired indicates whether user verification (PIN/biometrics) is required (-O verify-required).
	VerifyRequired bool

	// Provider specifies a custom PKCS#11 or FIDO provider library path.
	Provider string
}

// ImportYubiKeyOptions specifies parameters for discovering and importing keys from a YubiKey or hardware authenticator.
type ImportYubiKeyOptions struct {
	// Mode specifies import mode: "fido2" (resident keys via ssh-keygen -K) or "piv" (PKCS#11 smartcard).
	Mode string `json:"mode"`

	// TargetDir specifies destination directory for imported keys (defaults to ~/.ssh).
	TargetDir string `json:"target_dir"`

	// Passphrase specifies an optional passphrase for saving imported key handles.
	Passphrase string `json:"passphrase,omitempty"`

	// Provider specifies a custom PKCS#11 or FIDO provider library path.
	Provider string `json:"provider,omitempty"`

	// KeyType specifies the key format/algorithm for resident keys (e.g., "ed25519-sk", "ecdsa-sk", or "all").
	KeyType string `json:"key_type,omitempty"`
}

// DefaultKeyDir returns the standard ~/.ssh directory path.
func DefaultKeyDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		home = os.Getenv("HOME")
	}
	if home == "" {
		return ".ssh"
	}
	return filepath.Join(home, ".ssh")
}

// TildePath converts an absolute filesystem path in the user's home directory to a ~/ contracted path.
func TildePath(path string) string {
	if path == "" {
		return ""
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		home = os.Getenv("HOME")
	}
	if home != "" {
		cleanHome := filepath.Clean(home)
		cleanPath := filepath.Clean(path)
		if cleanPath == cleanHome {
			return "~"
		}
		if strings.HasPrefix(cleanPath, cleanHome+string(filepath.Separator)) {
			return "~/" + filepath.ToSlash(strings.TrimPrefix(cleanPath, cleanHome+string(filepath.Separator)))
		}
	}
	return path
}

// ExpandPath expands leading ~ or ~/ to the user's home directory.
func ExpandPath(path string) (string, error) {
	if path == "" {
		return "", nil
	}
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			home = os.Getenv("HOME")
		}
		if home == "" {
			return path, fmt.Errorf("unable to determine user home directory for path %q", path)
		}
		if path == "~" {
			return filepath.Clean(home), nil
		}
		return filepath.Clean(filepath.Join(home, path[2:])), nil
	}
	return filepath.Clean(path), nil
}

// FormatShortType returns a concise algorithm label.
func FormatShortType(keyType string) string {
	lower := strings.ToLower(keyType)
	switch {
	case strings.Contains(lower, "sk-ssh-ed25519") || strings.Contains(lower, "ed25519-sk"):
		return "ED25519-SK"
	case strings.Contains(lower, "sk-ecdsa") || strings.Contains(lower, "ecdsa-sk"):
		return "ECDSA-SK"
	case strings.Contains(lower, "ed25519"):
		return "ED25519"
	case strings.Contains(lower, "rsa"):
		return "RSA"
	case strings.Contains(lower, "ecdsa"):
		return "ECDSA"
	case strings.Contains(lower, "dsa"):
		return "DSA"
	default:
		return strings.ToUpper(strings.TrimPrefix(keyType, "ssh-"))
	}
}

// IsFIDOKeyType reports whether the key type is a FIDO2 security key.
func IsFIDOKeyType(keyType string) bool {
	lower := strings.ToLower(keyType)
	return strings.Contains(lower, "-sk") || strings.Contains(lower, "sk-")
}

// ListKeys discovers and parses all SSH keys in the given directory (defaulting to ~/.ssh).
// It also queries the running ssh-agent to check if keys are currently loaded.
func ListKeys(dir string) ([]SSHKey, error) {
	if dir == "" {
		dir = DefaultKeyDir()
	} else {
		var err error
		dir, err = ExpandPath(dir)
		if err != nil {
			return nil, err
		}
	}

	if _, err := os.Stat(dir); os.IsNotExist(err) {
		return nil, nil
	}

	agentFingerprints := GetAgentFingerprints()

	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("failed to read key directory %q: %w", dir, err)
	}

	var keys []SSHKey
	seenPaths := make(map[string]bool)

	// 1. Process all .pub files first
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".pub") {
			continue
		}

		pubPath := filepath.Join(dir, entry.Name())
		privPath := strings.TrimSuffix(pubPath, ".pub")

		key, err := ParsePublicKeyFile(pubPath)
		if err != nil {
			log.Printf("[sshkey] Warning: Failed to parse public key %q: %v", pubPath, err)
			continue
		}

		if _, err := os.Stat(privPath); err == nil {
			key.HasPrivate = true
			key.Path = privPath
		} else {
			key.HasPrivate = false
			key.Path = pubPath
		}

		if agentFingerprints[key.Fingerprint] {
			key.InAgent = true
		}

		seenPaths[privPath] = true
		seenPaths[pubPath] = true
		keys = append(keys, *key)
	}

	// 2. Scan for private keys without a .pub file (e.g. id_ed25519 without id_ed25519.pub)
	for _, entry := range entries {
		if entry.IsDir() || strings.HasSuffix(entry.Name(), ".pub") || strings.HasPrefix(entry.Name(), "known_hosts") || entry.Name() == "config" || strings.HasPrefix(entry.Name(), "authorized_keys") {
			continue
		}

		privPath := filepath.Join(dir, entry.Name())
		if seenPaths[privPath] {
			continue
		}

		key, err := ParsePrivateKeyFile(privPath)
		if err == nil && key != nil {
			if agentFingerprints[key.Fingerprint] {
				key.InAgent = true
			}
			seenPaths[privPath] = true
			keys = append(keys, *key)
		}
	}

	return keys, nil
}

// ParsePublicKeyFile reads and decodes an OpenSSH public key file.
func ParsePublicKeyFile(pubPath string) (*SSHKey, error) {
	data, err := os.ReadFile(pubPath)
	if err != nil {
		return nil, fmt.Errorf("failed to read public key %q: %w", pubPath, err)
	}

	fi, _ := os.Stat(pubPath)
	modTime := time.Time{}
	if fi != nil {
		modTime = fi.ModTime()
	}

	rawPub := strings.TrimSpace(string(data))
	lines := strings.Split(rawPub, "\n")
	firstLine := ""
	for _, l := range lines {
		l = strings.TrimSpace(l)
		if l != "" && !strings.HasPrefix(l, "#") {
			firstLine = l
			break
		}
	}
	if firstLine == "" {
		return nil, fmt.Errorf("empty public key file %q", pubPath)
	}

	pubKey, comment, _, _, err := ssh.ParseAuthorizedKey([]byte(firstLine))
	if err == nil {
		keyType := pubKey.Type()
		shortType := FormatShortType(keyType)
		fingerprint := ssh.FingerprintSHA256(pubKey)
		isFIDO := IsFIDOKeyType(keyType)

		return &SSHKey{
			PubPath:     pubPath,
			Type:        keyType,
			ShortType:   shortType,
			Fingerprint: fingerprint,
			Comment:     strings.TrimSpace(comment),
			PublicKey:   firstLine,
			IsFIDO:      isFIDO,
			ModTime:     modTime,
		}, nil
	}

	// Fallback field parsing for key types not supported by x/crypto/ssh
	fields := strings.Fields(firstLine)
	if len(fields) >= 2 {
		keyType := fields[0]
		shortType := FormatShortType(keyType)
		keyComment := ""
		if len(fields) > 2 {
			keyComment = strings.Join(fields[2:], " ")
		}
		isFIDO := IsFIDOKeyType(keyType)
		return &SSHKey{
			PubPath:     pubPath,
			Type:        keyType,
			ShortType:   shortType,
			Fingerprint: "SHA256:(custom/fido)",
			Comment:     keyComment,
			PublicKey:   firstLine,
			IsFIDO:      isFIDO,
			ModTime:     modTime,
		}, nil
	}

	return nil, fmt.Errorf("failed to parse authorized key in %q: %w", pubPath, err)
}

// ParsePrivateKeyFile reads and attempts to parse a private key file when no .pub file exists.
func ParsePrivateKeyFile(privPath string) (*SSHKey, error) {
	data, err := os.ReadFile(privPath)
	if err != nil {
		return nil, err
	}
	// Memory hygiene: the file contents are key material — zero the in-process
	// copy as soon as parsing is done (error paths included).
	defer memzero.Bytes(data)

	fi, _ := os.Stat(privPath)
	modTime := time.Time{}
	if fi != nil {
		modTime = fi.ModTime()
	}

	// Try parsing without passphrase
	signer, err := ssh.ParsePrivateKey(data)
	if err != nil {
		// If encrypted or unparseable, return nil error so caller can skip or inspect
		return nil, err
	}

	pubKey := signer.PublicKey()
	keyType := pubKey.Type()
	shortType := FormatShortType(keyType)
	fingerprint := ssh.FingerprintSHA256(pubKey)
	isFIDO := IsFIDOKeyType(keyType)
	rawPub := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pubKey)))

	return &SSHKey{
		Path:        privPath,
		PubPath:     privPath + ".pub",
		Type:        keyType,
		ShortType:   shortType,
		Fingerprint: fingerprint,
		PublicKey:   rawPub,
		HasPrivate:  true,
		IsFIDO:      isFIDO,
		ModTime:     modTime,
	}, nil
}

// GetAgentFingerprints queries the local ssh-agent via SSH_AUTH_SOCK and returns a set of active fingerprints.
func GetAgentFingerprints() map[string]bool {
	fps := make(map[string]bool)
	sock := os.Getenv("SSH_AUTH_SOCK")
	if sock == "" {
		return fps
	}

	conn, err := net.Dial("unix", sock)
	if err != nil {
		return fps
	}
	defer conn.Close()

	ag := agent.NewClient(conn)
	agentKeys, err := ag.List()
	if err != nil {
		return fps
	}

	for _, k := range agentKeys {
		if pubKey, err := ssh.ParsePublicKey(k.Blob); err == nil {
			fps[ssh.FingerprintSHA256(pubKey)] = true
		}
	}

	return fps
}

// GenerateKey generates an SSH key pair according to the specified options and writes it to disk.
func GenerateKey(opts KeyGenOptions, bundleBinDir string) (*SSHKey, error) {
	if opts.Type == "" {
		opts.Type = "ed25519"
	}
	opts.Type = strings.ToLower(strings.TrimSpace(opts.Type))

	keyDir := opts.KeyDir
	if keyDir == "" {
		keyDir = DefaultKeyDir()
	} else {
		var err error
		keyDir, err = ExpandPath(keyDir)
		if err != nil {
			return nil, err
		}
	}

	if err := os.MkdirAll(keyDir, 0700); err != nil {
		return nil, fmt.Errorf("failed to create ssh key directory %q: %w", keyDir, err)
	}

	filename := opts.Filename
	if filename == "" {
		switch opts.Type {
		case "rsa":
			filename = "id_rsa"
		case "ecdsa":
			filename = "id_ecdsa"
		case "ed25519-sk", "sk-ssh-ed25519@openssh.com":
			filename = "id_ed25519_sk"
		case "ecdsa-sk", "sk-ecdsa-sha2-nistp256@openssh.com":
			filename = "id_ecdsa_sk"
		default:
			filename = "id_ed25519"
		}
	}

	var privPath string
	if filepath.IsAbs(filename) {
		privPath = filename
	} else {
		privPath = filepath.Join(keyDir, filename)
	}

	pubPath := privPath + ".pub"

	// If FIDO / Security key type requested or custom bundle binary available, use ssh-keygen
	if IsFIDOKeyType(opts.Type) || bundleBinDir != "" {
		return generateWithSSHKeygen(opts, privPath, pubPath, bundleBinDir)
	}

	// Native Go Crypto Generation
	switch opts.Type {
	case "ed25519":
		return generateEd25519Key(opts, privPath, pubPath)
	case "rsa":
		return generateRSAKey(opts, privPath, pubPath)
	case "ecdsa":
		return generateECDSAKey(opts, privPath, pubPath)
	default:
		// Fallback to ssh-keygen subprocess
		return generateWithSSHKeygen(opts, privPath, pubPath, "")
	}
}

func generateEd25519Key(opts KeyGenOptions, privPath, pubPath string) (*SSHKey, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("ed25519 generation error: %w", err)
	}

	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		return nil, fmt.Errorf("ssh public key error: %w", err)
	}

	comment := opts.Comment
	pubBytes := ssh.MarshalAuthorizedKey(sshPub)
	if comment != "" {
		pubBytes = []byte(fmt.Sprintf("%s %s\n", strings.TrimSpace(string(pubBytes)), comment))
	}

	// Encode private key in OpenSSH PEM format (or PKCS#8)
	privBlock, err := ssh.MarshalPrivateKey(priv, comment)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal private key: %w", err)
	}
	// Memory hygiene: wipe the PEM encoding of the private key once written.
	pemData := pem.EncodeToMemory(privBlock)
	defer func() {
		memzero.Bytes(privBlock.Bytes)
		memzero.Bytes(pemData)
	}()

	if err := os.WriteFile(privPath, pemData, 0600); err != nil {
		return nil, fmt.Errorf("failed to write private key to %q: %w", privPath, err)
	}

	if err := os.WriteFile(pubPath, pubBytes, 0644); err != nil {
		return nil, fmt.Errorf("failed to write public key to %q: %w", pubPath, err)
	}

	return &SSHKey{
		Path:        privPath,
		PubPath:     pubPath,
		Type:        sshPub.Type(),
		ShortType:   "ED25519",
		Fingerprint: ssh.FingerprintSHA256(sshPub),
		Comment:     comment,
		PublicKey:   strings.TrimSpace(string(pubBytes)),
		HasPrivate:  true,
		IsFIDO:      false,
		ModTime:     time.Now(),
	}, nil
}

func generateRSAKey(opts KeyGenOptions, privPath, pubPath string) (*SSHKey, error) {
	bits := opts.Bits
	if bits < 2048 {
		bits = 4096
	}

	priv, err := rsa.GenerateKey(rand.Reader, bits)
	if err != nil {
		return nil, fmt.Errorf("rsa generation error: %w", err)
	}

	sshPub, err := ssh.NewPublicKey(&priv.PublicKey)
	if err != nil {
		return nil, fmt.Errorf("ssh public key error: %w", err)
	}

	comment := opts.Comment
	pubBytes := ssh.MarshalAuthorizedKey(sshPub)
	if comment != "" {
		pubBytes = []byte(fmt.Sprintf("%s %s\n", strings.TrimSpace(string(pubBytes)), comment))
	}

	privBlock, err := ssh.MarshalPrivateKey(priv, comment)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal rsa private key: %w", err)
	}
	// Memory hygiene: wipe the PEM encoding of the private key once written.
	pemData := pem.EncodeToMemory(privBlock)
	defer func() {
		memzero.Bytes(privBlock.Bytes)
		memzero.Bytes(pemData)
	}()

	if err := os.WriteFile(privPath, pemData, 0600); err != nil {
		return nil, fmt.Errorf("failed to write rsa private key to %q: %w", privPath, err)
	}

	if err := os.WriteFile(pubPath, pubBytes, 0644); err != nil {
		return nil, fmt.Errorf("failed to write rsa public key to %q: %w", pubPath, err)
	}

	return &SSHKey{
		Path:        privPath,
		PubPath:     pubPath,
		Type:        sshPub.Type(),
		ShortType:   "RSA",
		Bits:        bits,
		Fingerprint: ssh.FingerprintSHA256(sshPub),
		Comment:     comment,
		PublicKey:   strings.TrimSpace(string(pubBytes)),
		HasPrivate:  true,
		IsFIDO:      false,
		ModTime:     time.Now(),
	}, nil
}

func generateECDSAKey(opts KeyGenOptions, privPath, pubPath string) (*SSHKey, error) {
	var curve elliptic.Curve
	switch opts.Bits {
	case 384:
		curve = elliptic.P384()
	case 521:
		curve = elliptic.P521()
	default:
		curve = elliptic.P256()
	}

	priv, err := ecdsa.GenerateKey(curve, rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("ecdsa generation error: %w", err)
	}

	sshPub, err := ssh.NewPublicKey(&priv.PublicKey)
	if err != nil {
		return nil, fmt.Errorf("ssh public key error: %w", err)
	}

	comment := opts.Comment
	pubBytes := ssh.MarshalAuthorizedKey(sshPub)
	if comment != "" {
		pubBytes = []byte(fmt.Sprintf("%s %s\n", strings.TrimSpace(string(pubBytes)), comment))
	}

	privBlock, err := ssh.MarshalPrivateKey(priv, comment)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal ecdsa private key: %w", err)
	}
	// Memory hygiene: wipe the PEM encoding of the private key once written.
	pemData := pem.EncodeToMemory(privBlock)
	defer func() {
		memzero.Bytes(privBlock.Bytes)
		memzero.Bytes(pemData)
	}()

	if err := os.WriteFile(privPath, pemData, 0600); err != nil {
		return nil, fmt.Errorf("failed to write ecdsa private key to %q: %w", privPath, err)
	}

	if err := os.WriteFile(pubPath, pubBytes, 0644); err != nil {
		return nil, fmt.Errorf("failed to write ecdsa public key to %q: %w", pubPath, err)
	}

	return &SSHKey{
		Path:        privPath,
		PubPath:     pubPath,
		Type:        sshPub.Type(),
		ShortType:   "ECDSA",
		Fingerprint: ssh.FingerprintSHA256(sshPub),
		Comment:     comment,
		PublicKey:   strings.TrimSpace(string(pubBytes)),
		HasPrivate:  true,
		IsFIDO:      false,
		ModTime:     time.Now(),
	}, nil
}

func resolveBundle(bundleBinDir string) *bundle.Bundle {
	if bundleBinDir != "" {
		b := bundle.New(bundleBinDir)
		return b
	}
	if b, err := bundle.Find(); err == nil {
		return b
	}
	return nil
}

func resolveBundleBinDir(bundleBinDir string) string {
	b := resolveBundle(bundleBinDir)
	if b != nil {
		return b.Root()
	}
	return ""
}

// FindStandardFIDOProviders searches known filesystem locations for standard FIDO2/SK provider libraries.
func FindStandardFIDOProviders() []string {
	candidates := []string{
		"/opt/homebrew/lib/libsk-libfido2.dylib",
		"/usr/local/lib/libsk-libfido2.dylib",
		"/usr/lib/ssh/libsk-libfido2.so",
		"/usr/lib/x86_64-linux-gnu/libsk-libfido2.so",
		"/usr/lib/aarch64-linux-gnu/libsk-libfido2.so",
		"/usr/lib/libsk-libfido2.so",
	}
	var found []string
	for _, c := range candidates {
		if _, err := os.Stat(c); err == nil {
			found = append(found, c)
		}
	}
	return found
}

func resolveBinaryAndEnv(binaryName string, bundleBinDir string) (string, []string) {
	b := resolveBundle(bundleBinDir)
	binary := binaryName
	var env []string

	if b != nil {
		if p, err := b.BinaryPath(binaryName); err == nil {
			binary = p
		}
		if bEnv, err := b.Env(); err == nil {
			env = bEnv
		}
	}

	if env == nil {
		env = os.Environ()
		// If SSH_SK_HELPER is not in env, check if a known helper exists
		hasSKHelper := false
		for _, e := range env {
			if strings.HasPrefix(e, "SSH_SK_HELPER=") {
				hasSKHelper = true
				break
			}
		}
		if !hasSKHelper {
			for _, helperCand := range []string{
				"build/openssh/libexec/ssh-sk-helper",
				"/opt/homebrew/opt/openssh/libexec/ssh-sk-helper",
				"/usr/local/opt/openssh/libexec/ssh-sk-helper",
				"/opt/homebrew/libexec/ssh-sk-helper",
				"/usr/local/libexec/ssh-sk-helper",
				"/usr/lib/ssh/ssh-sk-helper",
			} {
				if fi, err := os.Stat(helperCand); err == nil && !fi.IsDir() {
					if abs, err := filepath.Abs(helperCand); err == nil {
						env = append(env, "SSH_SK_HELPER="+abs)
						break
					}
				}
			}
		}
	}

	return binary, env
}

func generateWithSSHKeygen(opts KeyGenOptions, privPath, pubPath, bundleBinDir string) (*SSHKey, error) {
	binary, env := resolveBinaryAndEnv("ssh-keygen", bundleBinDir)

	// Memory hygiene: hold the passphrase in a wipeable buffer for the duration
	// of the call. (Limitation: exec.Cmd args are immutable Go strings, so a
	// copy unavoidably lives in the argv while ssh-keygen runs — and argv is
	// world-readable via ps. ssh-keygen has no passphrase env/pipe option;
	// interactive prompting is the only argv-free path.)
	pass := memzero.NewSecureBufferFromString(opts.Passphrase)
	defer pass.Destroy()

	args := []string{
		"-t", opts.Type,
		"-f", privPath,
		"-N", pass.String(),
	}

	if opts.Bits > 0 && (opts.Type == "rsa" || opts.Type == "ecdsa") {
		args = append(args, "-b", fmt.Sprintf("%d", opts.Bits))
	}

	if opts.Comment != "" {
		args = append(args, "-C", opts.Comment)
	}

	if opts.Resident {
		args = append(args, "-O", "resident")
	}

	if opts.VerifyRequired {
		args = append(args, "-O", "verify-required")
	}

	provider := opts.Provider
	b := resolveBundle(bundleBinDir)
	if provider == "" && IsFIDOKeyType(opts.Type) && b == nil {
		fidoLibs := FindStandardFIDOProviders()
		if len(fidoLibs) > 0 {
			provider = fidoLibs[0]
		}
	}
	if provider != "" {
		args = append(args, "-w", provider)
	}

	cmd := exec.Command(binary, args...)
	cmd.Env = env

	out, err := cmd.CombinedOutput()
	if err != nil {
		outStr := strings.TrimSpace(string(out))
		// FIDO2/-sk key generation requires an interactive terminal for
		// "touch your security key" prompts and PIN entry. In non-interactive
		// contexts ssh-keygen fails reading the PIN from the terminal.
		if IsFIDOKeyType(opts.Type) && (strings.Contains(strings.ToLower(outStr), "ioctl") ||
			strings.Contains(strings.ToLower(outStr), "terminal") ||
			strings.Contains(strings.ToLower(outStr), "pin")) {
			return nil, fmt.Errorf("security key generation requires an interactive terminal (touch/PIN prompt): %s", outStr)
		}
		return nil, fmt.Errorf("ssh-keygen failed (%v): %s", err, outStr)
	}

	return ParsePublicKeyFile(pubPath)
}

// BuildKeyGenShellCmd constructs an *exec.Cmd to run ssh-keygen interactively (attached to a TTY)
// so the user can respond to hardware prompts such as "Please touch your YubiKey" or PIN entry
// when generating -sk (FIDO2/security key) keys. The caller is responsible for attaching the
// command to a terminal (e.g. via tea.ExecProcess or a PTY session).
func BuildKeyGenShellCmd(opts KeyGenOptions, bundleBinDir string) (*exec.Cmd, error) {
	if opts.Type == "" {
		opts.Type = "ed25519"
	}
	opts.Type = strings.ToLower(strings.TrimSpace(opts.Type))

	keyDir := opts.KeyDir
	if keyDir == "" {
		keyDir = DefaultKeyDir()
	} else {
		var err error
		keyDir, err = ExpandPath(keyDir)
		if err != nil {
			return nil, err
		}
	}

	if err := os.MkdirAll(keyDir, 0700); err != nil {
		return nil, fmt.Errorf("failed to create ssh key directory %q: %w", keyDir, err)
	}

	filename := opts.Filename
	if filename == "" {
		switch opts.Type {
		case "ed25519-sk", "sk-ssh-ed25519@openssh.com":
			filename = "id_ed25519_sk"
		case "ecdsa-sk", "sk-ecdsa-sha2-nistp256@openssh.com":
			filename = "id_ecdsa_sk"
		default:
			filename = "id_ed25519"
		}
	}

	var privPath string
	if filepath.IsAbs(filename) {
		privPath = filename
	} else {
		privPath = filepath.Join(keyDir, filename)
	}

	binary, env := resolveBinaryAndEnv("ssh-keygen", bundleBinDir)
	b := resolveBundle(bundleBinDir)

	// Memory hygiene: wipeable copy of the passphrase for building argv (see
	// generateWithSSHKeygen for the argv-immutability limitation).
	pass := memzero.NewSecureBufferFromString(opts.Passphrase)
	defer pass.Destroy()

	args := []string{
		"-t", opts.Type,
		"-f", privPath,
		"-N", pass.String(),
	}

	if opts.Comment != "" {
		args = append(args, "-C", opts.Comment)
	}
	if opts.Resident {
		args = append(args, "-O", "resident")
	}
	if opts.VerifyRequired {
		args = append(args, "-O", "verify-required")
	}

	provider := opts.Provider
	if provider == "" && b == nil && IsFIDOKeyType(opts.Type) {
		fidoLibs := FindStandardFIDOProviders()
		if len(fidoLibs) > 0 {
			provider = fidoLibs[0]
		}
	}
	if provider != "" {
		args = append(args, "-w", provider)
	}

	cmd := exec.Command(binary, args...)
	cmd.Dir = keyDir
	cmd.Env = env
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	return cmd, nil
}

// DiscoverResidentKeys downloads and discovers resident keys from an attached FIDO2 authenticator (such as a YubiKey)
// into targetDir using ssh-keygen -K (optionally specifying keyType like "ed25519-sk" or "ecdsa-sk"), and returns the discovered SSH keys.
func DiscoverResidentKeys(targetDir string, passphrase string, provider string, bundleBinDir string, keyTypes ...string) ([]SSHKey, error) {
	return ImportResidentKeys(targetDir, passphrase, provider, bundleBinDir, keyTypes...)
}

// ImportResidentKeys downloads resident keys from an attached FIDO2 authenticator (such as a YubiKey)
// into targetDir using ssh-keygen -K (optionally specifying keyType like "ed25519-sk" or "ecdsa-sk").
func ImportResidentKeys(targetDir string, passphrase string, provider string, bundleBinDir string, keyTypes ...string) ([]SSHKey, error) {
	bundleBinDir = resolveBundleBinDir(bundleBinDir)
	if targetDir == "" {
		targetDir = DefaultKeyDir()
	} else {
		var err error
		targetDir, err = ExpandPath(targetDir)
		if err != nil {
			return nil, err
		}
	}

	if err := os.MkdirAll(targetDir, 0700); err != nil {
		return nil, fmt.Errorf("failed to create target directory %q: %w", targetDir, err)
	}

	// Capture list of existing files in targetDir prior to download
	beforeEntries, _ := os.ReadDir(targetDir)
	beforeMap := make(map[string]os.FileInfo)
	for _, e := range beforeEntries {
		if fi, err := e.Info(); err == nil {
			beforeMap[e.Name()] = fi
		}
	}

	binary, env := resolveBinaryAndEnv("ssh-keygen", bundleBinDir)
	b := resolveBundle(bundleBinDir)

	// Memory hygiene: wipeable copy of the passphrase for building the
	// ssh-keygen -K argv (see generateWithSSHKeygen for the limitation note).
	pass := memzero.NewSecureBufferFromString(passphrase)
	defer pass.Destroy()

	if provider == "" && b == nil {
		fidoLibs := FindStandardFIDOProviders()
		if len(fidoLibs) > 0 {
			provider = fidoLibs[0]
		}
	}

	var keyType string
	if len(keyTypes) > 0 {
		keyType = strings.TrimSpace(keyTypes[0])
	}

	// Helper to run ssh-keygen [-t <type>] -K
	runSSHKeygenK := func(t string) ([]byte, error) {
		var args []string
		if t != "" && t != "all" {
			args = append(args, "-t", t)
		}
		args = append(args, "-K")
		args = append(args, "-N", pass.String())
		if provider != "" {
			args = append(args, "-w", provider)
		}

		cmd := exec.Command(binary, args...)
		cmd.Dir = targetDir
		cmd.Env = env
		return cmd.CombinedOutput()
	}

	var lastErr error
	var lastOut string
	success := false

	if keyType == "" || keyType == "all" {
		// Attempt ed25519-sk first as standard modern format, then ecdsa-sk if all requested or fallback
		typesToTry := []string{"ed25519-sk", "ecdsa-sk"}
		for _, t := range typesToTry {
			out, err := runSSHKeygenK(t)
			outStr := strings.TrimSpace(string(out))
			if err == nil {
				success = true
			} else {
				lastErr = err
				lastOut = outStr
			}
		}
		// If neither succeeded with explicit -t, try standard -K without -t as last ditch
		if !success {
			out, err := runSSHKeygenK("")
			outStr := strings.TrimSpace(string(out))
			if err == nil {
				success = true
			} else {
				lastErr = err
				lastOut = outStr
			}
		}
	} else {
		// Explicit key type requested (e.g. ed25519-sk or ecdsa-sk)
		out, err := runSSHKeygenK(keyType)
		outStr := strings.TrimSpace(string(out))
		if err == nil {
			success = true
		} else {
			lastErr = err
			lastOut = outStr
		}
	}

	if !success && lastErr != nil {
		if strings.Contains(strings.ToLower(lastOut), "no keys found") || strings.Contains(strings.ToLower(lastOut), "device not found") || strings.Contains(strings.ToLower(lastOut), "fido_dev_open") {
			return nil, fmt.Errorf("no resident keys found on YubiKey/FIDO device (%s)", lastOut)
		}
		return nil, fmt.Errorf("ssh-keygen -K failed (%v): %s", lastErr, lastOut)
	}

	// Check files created or modified after running ssh-keygen -K
	afterEntries, err := os.ReadDir(targetDir)
	if err != nil {
		return nil, fmt.Errorf("failed to read key directory after import: %w", err)
	}

	var importedKeys []SSHKey
	agentFingerprints := GetAgentFingerprints()

	for _, e := range afterEntries {
		name := e.Name()
		if !strings.HasSuffix(name, ".pub") {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}

		oldFi, existed := beforeMap[name]
		if !existed || fi.ModTime().After(oldFi.ModTime()) {
			pubPath := filepath.Join(targetDir, name)
			privPath := strings.TrimSuffix(pubPath, ".pub")

			key, err := ParsePublicKeyFile(pubPath)
			if err != nil {
				continue
			}

			if _, err := os.Stat(privPath); err == nil {
				key.HasPrivate = true
				key.Path = privPath
			} else {
				key.Path = pubPath
			}

			if agentFingerprints[key.Fingerprint] {
				key.InAgent = true
			}

			importedKeys = append(importedKeys, *key)
		}
	}

	if len(importedKeys) == 0 {
		// Fallback: check if existing resident key files are present in targetDir
		for _, e := range afterEntries {
			name := e.Name()
			if !strings.HasSuffix(name, ".pub") {
				continue
			}
			pubPath := filepath.Join(targetDir, name)
			privPath := strings.TrimSuffix(pubPath, ".pub")

			key, err := ParsePublicKeyFile(pubPath)
			if err != nil {
				continue
			}

			if key.IsFIDO || strings.Contains(name, "_sk") {
				if _, err := os.Stat(privPath); err == nil {
					key.HasPrivate = true
					key.Path = privPath
				} else {
					key.Path = pubPath
				}

				if agentFingerprints[key.Fingerprint] {
					key.InAgent = true
				}

				importedKeys = append(importedKeys, *key)
			}
		}
	}

	if len(importedKeys) == 0 {
		if lastOut != "" {
			return nil, fmt.Errorf("no resident keys found on YubiKey/FIDO device (%s)", lastOut)
		}
		return nil, fmt.Errorf("no resident keys found on device (ssh-keygen -K)")
	}

	return importedKeys, nil
}

// FindStandardPKCS11Providers searches known filesystem locations for YubiKey/Smartcard PKCS#11 libraries.
func FindStandardPKCS11Providers() []string {
	candidates := []string{
		"/opt/homebrew/lib/libykcs11.dylib",
		"/usr/local/lib/libykcs11.dylib",
		"/opt/homebrew/lib/opensc-pkcs11.dylib",
		"/usr/local/lib/opensc-pkcs11.dylib",
		"/Library/OpenSC/lib/opensc-pkcs11.so",
		"/usr/lib/x86_64-linux-gnu/libykcs11.so",
		"/usr/lib/aarch64-linux-gnu/libykcs11.so",
		"/usr/lib/libykcs11.so",
		"/usr/lib/x86_64-linux-gnu/opensc-pkcs11.so",
		"/usr/lib/opensc-pkcs11.so",
		"/usr/lib/ssh/opensc-pkcs11.so",
	}
	var found []string
	for _, c := range candidates {
		if _, err := os.Stat(c); err == nil {
			found = append(found, c)
		}
	}
	return found
}

// ImportPKCS11Keys extracts public keys from a smartcard/YubiKey PIV applet via ssh-keygen -D.
func ImportPKCS11Keys(providerLib string, targetDir string, bundleBinDir string) ([]SSHKey, error) {
	bundleBinDir = resolveBundleBinDir(bundleBinDir)
	if providerLib == "" {
		found := FindStandardPKCS11Providers()
		if len(found) > 0 {
			providerLib = found[0]
		} else {
			return nil, fmt.Errorf("no PKCS#11 provider library found (install ykcs11 or opensc-pkcs11, or specify provider path)")
		}
	}

	if targetDir == "" {
		targetDir = DefaultKeyDir()
	} else {
		var err error
		targetDir, err = ExpandPath(targetDir)
		if err != nil {
			return nil, err
		}
	}

	if err := os.MkdirAll(targetDir, 0700); err != nil {
		return nil, fmt.Errorf("failed to create target directory %q: %w", targetDir, err)
	}

	binary, env := resolveBinaryAndEnv("ssh-keygen", bundleBinDir)

	cmd := exec.Command(binary, "-D", providerLib)
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("failed to extract keys from PKCS#11 provider %q (%v): %s", providerLib, err, strings.TrimSpace(string(out)))
	}

	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	var importedKeys []SSHKey
	agentFingerprints := GetAgentFingerprints()

	for idx, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		pubKey, comment, _, _, err := ssh.ParseAuthorizedKey([]byte(line))
		if err != nil {
			continue
		}

		keyType := pubKey.Type()
		shortType := FormatShortType(keyType)
		fingerprint := ssh.FingerprintSHA256(pubKey)
		if comment == "" {
			comment = fmt.Sprintf("yubikey-piv-%d", idx+1)
		}

		// Save public key file
		filename := fmt.Sprintf("id_yubikey_piv_%d.pub", idx+1)
		pubPath := filepath.Join(targetDir, filename)
		_ = os.WriteFile(pubPath, []byte(fmt.Sprintf("%s %s\n", strings.TrimSpace(line), comment)), 0644)

		k := SSHKey{
			Path:        pubPath,
			PubPath:     pubPath,
			Type:        keyType,
			ShortType:   shortType,
			Fingerprint: fingerprint,
			Comment:     comment,
			PublicKey:   line,
			HasPrivate:  false,
			InAgent:     agentFingerprints[fingerprint],
			IsFIDO:      false,
			ModTime:     time.Now(),
		}
		importedKeys = append(importedKeys, k)
	}

	if len(importedKeys) == 0 {
		return nil, fmt.Errorf("no keys extracted from PKCS#11 provider %q", providerLib)
	}

	return importedKeys, nil
}

// BuildImportYubiKeyShellCmd constructs an *exec.Cmd to execute ssh-keygen in an interactive process for importing YubiKey keys.
func BuildImportYubiKeyShellCmd(opts ImportYubiKeyOptions, bundleBinDir string) (*exec.Cmd, error) {
	bundleBinDir = resolveBundleBinDir(bundleBinDir)
	targetDir := opts.TargetDir
	if targetDir == "" {
		targetDir = DefaultKeyDir()
	} else {
		var err error
		targetDir, err = ExpandPath(targetDir)
		if err != nil {
			return nil, err
		}
	}

	if err := os.MkdirAll(targetDir, 0700); err != nil {
		return nil, fmt.Errorf("failed to create target directory %q: %w", targetDir, err)
	}

	binary, env := resolveBinaryAndEnv("ssh-keygen", bundleBinDir)
	b := resolveBundle(bundleBinDir)

	mode := strings.ToLower(strings.TrimSpace(opts.Mode))
	var args []string

	if mode == "piv" || mode == "pkcs11" || mode == "smartcard" {
		providerLib := opts.Provider
		if providerLib == "" {
			found := FindStandardPKCS11Providers()
			if len(found) > 0 {
				providerLib = found[0]
			}
		}
		if providerLib != "" {
			args = append(args, "-D", providerLib)
		} else {
			args = append(args, "-D", "pkcs11")
		}
	} else {
		// Default to FIDO2 resident keys: ssh-keygen [-t type] -K [-w provider]
		keyType := strings.TrimSpace(opts.KeyType)
		if keyType != "" && keyType != "all" {
			args = append(args, "-t", keyType)
		}
		args = append(args, "-K")

		provider := opts.Provider
		if provider == "" && b == nil {
			fidoLibs := FindStandardFIDOProviders()
			if len(fidoLibs) > 0 {
				provider = fidoLibs[0]
			}
		}
		if provider != "" {
			args = append(args, "-w", provider)
		}
	}

	cmd := exec.Command(binary, args...)
	cmd.Dir = targetDir
	cmd.Env = env
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	return cmd, nil
}

// ImportYubiKeyKeys imports keys from an attached YubiKey or security token based on options.
func ImportYubiKeyKeys(opts ImportYubiKeyOptions, bundleBinDir string) ([]SSHKey, error) {
	mode := strings.ToLower(strings.TrimSpace(opts.Mode))
	if mode == "piv" || mode == "pkcs11" || mode == "smartcard" {
		return ImportPKCS11Keys(opts.Provider, opts.TargetDir, bundleBinDir)
	}
	// Default to FIDO2 resident keys
	return ImportResidentKeys(opts.TargetDir, opts.Passphrase, opts.Provider, bundleBinDir, opts.KeyType)
}

// DeleteKey removes the private key and public key file from disk.
func DeleteKey(keyPath string) error {
	if keyPath == "" {
		return fmt.Errorf("key path cannot be empty")
	}

	var errs []string

	privPath := keyPath
	if strings.HasSuffix(keyPath, ".pub") {
		privPath = strings.TrimSuffix(keyPath, ".pub")
	}
	pubPath := privPath + ".pub"

	if err := os.Remove(privPath); err != nil && !os.IsNotExist(err) {
		errs = append(errs, fmt.Sprintf("failed to remove private key %s: %v", privPath, err))
	}

	if err := os.Remove(pubPath); err != nil && !os.IsNotExist(err) {
		errs = append(errs, fmt.Sprintf("failed to remove public key %s: %v", pubPath, err))
	}

	if len(errs) > 0 {
		return fmt.Errorf("%s", strings.Join(errs, "; "))
	}

	return nil
}

// AddKeyToAgent loads the specified private key into the running ssh-agent via ssh-add.
func AddKeyToAgent(keyPath string, bundleBinDir string) error {
	privPath := keyPath
	if strings.HasSuffix(keyPath, ".pub") {
		privPath = strings.TrimSuffix(keyPath, ".pub")
	}

	binary, env := resolveBinaryAndEnv("ssh-add", bundleBinDir)

	cmd := exec.Command(binary, privPath)
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("ssh-add error (%v): %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// RemoveKeyFromAgent unloads the specified private key from the running ssh-agent.
func RemoveKeyFromAgent(keyPath string, bundleBinDir string) error {
	privPath := keyPath
	if strings.HasSuffix(keyPath, ".pub") {
		privPath = strings.TrimSuffix(keyPath, ".pub")
	}

	binary, env := resolveBinaryAndEnv("ssh-add", bundleBinDir)

	cmd := exec.Command(binary, "-d", privPath)
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("ssh-add -d error (%v): %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// GetPublicKeyForInsertion returns a clean, single-line OpenSSH authorized_keys format string
// suitable for copying to clipboard and inserting into authorized_keys or cloud/git providers.
func GetPublicKeyForInsertion(key SSHKey) string {
	// 1. If key.PublicKey is already populated, clean and return it
	if strings.TrimSpace(key.PublicKey) != "" {
		pub := strings.TrimSpace(key.PublicKey)
		lines := strings.Split(pub, "\n")
		for _, l := range lines {
			l = strings.TrimSpace(l)
			if l != "" && !strings.HasPrefix(l, "#") {
				return l
			}
		}
	}

	// 2. If .pub file exists on disk, read it
	pubPath := key.PubPath
	if pubPath == "" && key.Path != "" && !strings.HasSuffix(key.Path, ".pub") {
		pubPath = key.Path + ".pub"
	}
	if pubPath != "" {
		if data, err := os.ReadFile(pubPath); err == nil {
			lines := strings.Split(strings.TrimSpace(string(data)), "\n")
			for _, l := range lines {
				l = strings.TrimSpace(l)
				if l != "" && !strings.HasPrefix(l, "#") {
					return l
				}
			}
		}
	}

	// 3. If private key exists, attempt to extract the public key
	if key.Path != "" {
		if parsedKey, err := ParsePrivateKeyFile(key.Path); err == nil && parsedKey != nil && parsedKey.PublicKey != "" {
			return strings.TrimSpace(parsedKey.PublicKey)
		}
		// Fallback to ssh-keygen -y -f <path>
		binary, env := resolveBinaryAndEnv("ssh-keygen", "")
		cmd := exec.Command(binary, "-y", "-f", key.Path)
		cmd.Env = env
		if out, err := cmd.Output(); err == nil && len(out) > 0 {
			line := strings.TrimSpace(string(out))
			if line != "" {
				if key.Comment != "" && !strings.Contains(line, key.Comment) {
					line = fmt.Sprintf("%s %s", line, key.Comment)
				}
				return line
			}
		}
	}

	return ""
}

// CopyToClipboard copies the given text to the clipboard using native system
// clipboard tools and emits terminal OSC 52 sequences, delegating to the
// shared clipboard package. Content is classified automatically: public keys
// and fingerprints are plain copies; anything that looks like private key
// material or an embedded credential auto-clears after the sensitive TTL.
func CopyToClipboard(text string) error {
	text = strings.TrimSpace(text)
	if text == "" {
		return fmt.Errorf("no key content to copy")
	}
	return clipboard.Copy(text)
}
