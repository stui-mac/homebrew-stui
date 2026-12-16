package sshkey

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGenerateAndParseEd25519Key(t *testing.T) {
	tmpDir := t.TempDir()

	opts := KeyGenOptions{
		Type:     "ed25519",
		Comment:  "testuser@example.com",
		Filename: "id_ed25519_test",
		KeyDir:   tmpDir,
	}

	key, err := GenerateKey(opts, "")
	if err != nil {
		t.Fatalf("GenerateKey failed: %v", err)
	}

	if key == nil {
		t.Fatal("expected non-nil SSHKey")
	}

	if key.ShortType != "ED25519" {
		t.Errorf("expected ShortType 'ED25519', got %q", key.ShortType)
	}

	if !strings.HasPrefix(key.Fingerprint, "SHA256:") {
		t.Errorf("expected SHA256 fingerprint, got %q", key.Fingerprint)
	}

	if key.Comment != "testuser@example.com" {
		t.Errorf("expected comment 'testuser@example.com', got %q", key.Comment)
	}

	if !key.HasPrivate {
		t.Errorf("expected HasPrivate=true")
	}

	if !strings.HasPrefix(key.PublicKey, "ssh-ed25519 ") {
		t.Errorf("expected public key to start with 'ssh-ed25519 ', got %q", key.PublicKey)
	}

	// ListKeys in directory
	keys, err := ListKeys(tmpDir)
	if err != nil {
		t.Fatalf("ListKeys failed: %v", err)
	}

	if len(keys) != 1 {
		t.Fatalf("expected 1 key in list, got %d", len(keys))
	}

	if keys[0].Fingerprint != key.Fingerprint {
		t.Errorf("expected listed key fingerprint %q, got %q", key.Fingerprint, keys[0].Fingerprint)
	}

	// Delete key
	if err := DeleteKey(key.Path); err != nil {
		t.Fatalf("DeleteKey failed: %v", err)
	}

	// Verify files removed
	if _, err := os.Stat(key.Path); !os.IsNotExist(err) {
		t.Errorf("expected private key file to be removed")
	}
	if _, err := os.Stat(key.PubPath); !os.IsNotExist(err) {
		t.Errorf("expected public key file to be removed")
	}
}

func TestGenerateAndParseRSAKey(t *testing.T) {
	tmpDir := t.TempDir()

	opts := KeyGenOptions{
		Type:     "rsa",
		Bits:     2048,
		Comment:  "rsa-key@test",
		Filename: "id_rsa_test",
		KeyDir:   tmpDir,
	}

	key, err := GenerateKey(opts, "")
	if err != nil {
		t.Fatalf("GenerateKey RSA failed: %v", err)
	}

	if key.ShortType != "RSA" {
		t.Errorf("expected ShortType 'RSA', got %q", key.ShortType)
	}

	if key.Bits != 2048 {
		t.Errorf("expected 2048 bits, got %d", key.Bits)
	}

	if !strings.HasPrefix(key.PublicKey, "ssh-rsa ") {
		t.Errorf("expected public key to start with 'ssh-rsa ', got %q", key.PublicKey)
	}
}

func TestGenerateAndParseECDSAKey(t *testing.T) {
	tmpDir := t.TempDir()

	opts := KeyGenOptions{
		Type:     "ecdsa",
		Bits:     256,
		Comment:  "ecdsa-key@test",
		Filename: "id_ecdsa_test",
		KeyDir:   tmpDir,
	}

	key, err := GenerateKey(opts, "")
	if err != nil {
		t.Fatalf("GenerateKey ECDSA failed: %v", err)
	}

	if key.ShortType != "ECDSA" {
		t.Errorf("expected ShortType 'ECDSA', got %q", key.ShortType)
	}

	if !strings.HasPrefix(key.PublicKey, "ecdsa-sha2-nistp256 ") {
		t.Errorf("expected public key to start with 'ecdsa-sha2-nistp256 ', got %q", key.PublicKey)
	}
}

func TestParseFIDOKeyType(t *testing.T) {
	pubContent := "sk-ssh-ed25519@openssh.com AAAAGnNrLXNzaC1lZDI1NTE5QG9wZW5zc2guY29tAAAAIIn9zS5fQ9k1234567890abcdef fake-yubikey\n"
	tmpDir := t.TempDir()
	pubFile := filepath.Join(tmpDir, "id_ed25519_sk.pub")

	if err := os.WriteFile(pubFile, []byte(pubContent), 0644); err != nil {
		t.Fatalf("failed to write mock FIDO pub key: %v", err)
	}

	key, err := ParsePublicKeyFile(pubFile)
	if err != nil {
		t.Fatalf("ParsePublicKeyFile failed: %v", err)
	}

	if !key.IsFIDO {
		t.Errorf("expected IsFIDO=true")
	}

	if key.ShortType != "ED25519-SK" {
		t.Errorf("expected ShortType 'ED25519-SK', got %q", key.ShortType)
	}

	if key.Comment != "fake-yubikey" {
		t.Errorf("expected comment 'fake-yubikey', got %q", key.Comment)
	}
}

func TestFindStandardPKCS11Providers(t *testing.T) {
	// Should not panic or fail
	providers := FindStandardPKCS11Providers()
	t.Logf("Found %d standard PKCS#11 providers on system: %v", len(providers), providers)
}

func TestImportYubiKeyOptions(t *testing.T) {
	tmpDir := t.TempDir()

	// 1. Test FIDO2 import handling. This shells out to ssh-keygen -K which
	// probes an attached FIDO2 authenticator and blocks on a PIN prompt if one
	// is present, so it only runs when opted in via STUI_FIDO_HW_TESTS=1.
	if os.Getenv("STUI_FIDO_HW_TESTS") != "1" {
		t.Log("Skipping hardware FIDO2 import; set STUI_FIDO_HW_TESTS=1 to enable")
	} else {
		optsFIDO := ImportYubiKeyOptions{
			Mode:      "fido2",
			TargetDir: tmpDir,
		}

		_, err := ImportYubiKeyKeys(optsFIDO, "")
		// On systems without a connected hardware token, it should return an informative error (e.g. no keys found)
		if err == nil {
			t.Logf("Successfully imported resident keys (if hardware token present)")
		} else {
			t.Logf("Expected error when no physical hardware token: %v", err)
		}
	}

	// 2. Test Smartcard / PIV import handling with a mock provider or invalid provider
	optsPIV := ImportYubiKeyOptions{
		Mode:      "piv",
		TargetDir: tmpDir,
		Provider:  "/nonexistent/libykcs11.so",
	}

	_, err := ImportYubiKeyKeys(optsPIV, "")
	if err == nil {
		t.Errorf("expected error with nonexistent provider library")
	}
}

func TestBuildImportYubiKeyShellCmd(t *testing.T) {
	tmpDir := t.TempDir()

	// 1. Test FIDO2 mode with specific key type
	optsFIDO := ImportYubiKeyOptions{
		Mode:      "fido2",
		KeyType:   "ed25519-sk",
		TargetDir: filepath.Join(tmpDir, "fido_sub"),
		Provider:  "/usr/lib/custom-fido.so",
	}

	cmdFIDO, err := BuildImportYubiKeyShellCmd(optsFIDO, "")
	if err != nil {
		t.Fatalf("BuildImportYubiKeyShellCmd failed: %v", err)
	}
	if cmdFIDO == nil {
		t.Fatalf("expected non-nil cmd")
	}

	if cmdFIDO.Path == "" {
		t.Fatalf("expected non-empty command path")
	}
	argsFIDO := strings.Join(cmdFIDO.Args, " ")
	if !strings.Contains(argsFIDO, "-t ed25519-sk") {
		t.Errorf("expected -t ed25519-sk in args, got: %s", argsFIDO)
	}
	if !strings.Contains(argsFIDO, "-K") {
		t.Errorf("expected -K in args, got: %s", argsFIDO)
	}
	if !strings.Contains(argsFIDO, "-w /usr/lib/custom-fido.so") {
		t.Errorf("expected -w in args, got: %s", argsFIDO)
	}
	if strings.Contains(argsFIDO, "SHELL") {
		t.Errorf("expected no shell fallback in args, got: %s", argsFIDO)
	}
	if cmdFIDO.Dir != filepath.Join(tmpDir, "fido_sub") {
		t.Errorf("expected cmd.Dir %q, got %q", filepath.Join(tmpDir, "fido_sub"), cmdFIDO.Dir)
	}
	if cmdFIDO.Stdin != os.Stdin || cmdFIDO.Stdout != os.Stdout || cmdFIDO.Stderr != os.Stderr {
		t.Errorf("expected Stdin, Stdout, Stderr to be hooked to OS standard handles")
	}

	// 2. Test FIDO2 mode with 'all' format (should omit -t)
	optsAll := ImportYubiKeyOptions{
		Mode:      "fido2",
		KeyType:   "all",
		TargetDir: tmpDir,
	}
	cmdAll, err := BuildImportYubiKeyShellCmd(optsAll, "")
	if err != nil {
		t.Fatalf("BuildImportYubiKeyShellCmd failed: %v", err)
	}
	argsAll := strings.Join(cmdAll.Args, " ")
	if strings.Contains(argsAll, "-t") {
		t.Errorf("expected no -t flag for 'all', got: %s", argsAll)
	}
	if !strings.Contains(argsAll, "-K") {
		t.Errorf("expected -K flag, got: %s", argsAll)
	}

	// 3. Test PIV mode
	optsPIV := ImportYubiKeyOptions{
		Mode:      "piv",
		TargetDir: tmpDir,
		Provider:  "/opt/homebrew/lib/libykcs11.dylib",
	}
	cmdPIV, err := BuildImportYubiKeyShellCmd(optsPIV, "")
	if err != nil {
		t.Fatalf("BuildImportYubiKeyShellCmd for PIV failed: %v", err)
	}
	argsPIV := strings.Join(cmdPIV.Args, " ")
	if !strings.Contains(argsPIV, "-D /opt/homebrew/lib/libykcs11.dylib") {
		t.Errorf("expected -D provider in PIV args, got: %s", argsPIV)
	}
	if strings.Contains(argsPIV, "SHELL") {
		t.Errorf("expected no shell fallback in PIV args, got: %s", argsPIV)
	}
}

func TestTildePath(t *testing.T) {
	home, _ := os.UserHomeDir()
	if home == "" {
		home = os.Getenv("HOME")
	}

	if home != "" {
		sshFile := filepath.Join(home, ".ssh", "id_ed25519")
		tilde := TildePath(sshFile)
		if tilde != "~/.ssh/id_ed25519" {
			t.Errorf("expected '~/.ssh/id_ed25519', got %q", tilde)
		}

		if TildePath(home) != "~" {
			t.Errorf("expected '~', got %q", TildePath(home))
		}
	}

	extPath := "/etc/ssh/ssh_host_rsa_key"
	if TildePath(extPath) != extPath {
		t.Errorf("expected %q, got %q", extPath, TildePath(extPath))
	}

	if TildePath("") != "" {
		t.Errorf("expected empty string for empty path, got %q", TildePath(""))
	}
}

func TestGetPublicKeyForInsertionAndClipboard(t *testing.T) {
	tmpDir := t.TempDir()

	opts := KeyGenOptions{
		Type:     "ed25519",
		Comment:  "copy-test@example.com",
		Filename: "id_ed25519_copy",
		KeyDir:   tmpDir,
	}

	key, err := GenerateKey(opts, "")
	if err != nil {
		t.Fatalf("GenerateKey failed: %v", err)
	}

	// 1. Test extraction from loaded SSHKey with PublicKey
	pubStr := GetPublicKeyForInsertion(*key)
	if !strings.HasPrefix(pubStr, "ssh-ed25519 ") {
		t.Errorf("expected pubStr to start with 'ssh-ed25519 ', got %q", pubStr)
	}
	if !strings.Contains(pubStr, "copy-test@example.com") {
		t.Errorf("expected pubStr to contain comment 'copy-test@example.com', got %q", pubStr)
	}
	if strings.Contains(pubStr, "\n") {
		t.Errorf("expected single-line public key without newlines, got %q", pubStr)
	}

	// 2. Test extraction when PublicKey field is empty but PubPath exists
	keyNoPubField := *key
	keyNoPubField.PublicKey = ""
	pubStr2 := GetPublicKeyForInsertion(keyNoPubField)
	if pubStr2 != pubStr {
		t.Errorf("expected %q, got %q", pubStr, pubStr2)
	}

	// 3. Test CopyToClipboard
	if err := CopyToClipboard(pubStr); err != nil {
		t.Errorf("CopyToClipboard failed: %v", err)
	}

	// 4. Test CopyToClipboard with empty string returns error
	if err := CopyToClipboard(""); err == nil {
		t.Errorf("expected error when copying empty string to clipboard")
	}
}

func TestDiscoverResidentKeys(t *testing.T) {
	tmpDir := t.TempDir()

	// Probing an attached FIDO2 authenticator with ssh-keygen -K is interactive:
	// it can block on a PIN prompt, which hangs unattended environments (e.g. CI
	// runners with a security key plugged in). Only run the hardware probing
	// when explicitly opted in via STUI_FIDO_HW_TESTS=1.
	if os.Getenv("STUI_FIDO_HW_TESTS") != "1" {
		t.Log("Skipping hardware FIDO2 probing; set STUI_FIDO_HW_TESTS=1 to enable")
	} else {
		// Test discovering resident keys via ssh-keygen -K without type and with explicit key types
		keys, err := DiscoverResidentKeys(tmpDir, "", "", "")
		if err == nil {
			t.Logf("Discovered %d resident keys via ssh-keygen -K: %v", len(keys), keys)
		} else {
			t.Logf("ssh-keygen -K result on host without hardware token: %v", err)
		}

		keysEd, errEd := DiscoverResidentKeys(tmpDir, "", "", "", "ed25519-sk")
		if errEd == nil {
			t.Logf("Discovered %d resident keys via ssh-keygen -t ed25519-sk -K: %v", len(keysEd), keysEd)
		} else {
			t.Logf("ssh-keygen -t ed25519-sk -K result: %v", errEd)
		}

		keysEc, errEc := DiscoverResidentKeys(tmpDir, "", "", "", "ecdsa-sk")
		if errEc == nil {
			t.Logf("Discovered %d resident keys via ssh-keygen -t ecdsa-sk -K: %v", len(keysEc), keysEc)
		} else {
			t.Logf("ssh-keygen -t ecdsa-sk -K result: %v", errEc)
		}
	}

	// Verify fallback when simulated resident key file is present
	fakePub := filepath.Join(tmpDir, "id_ed25519_sk_rk.pub")
	fakePriv := filepath.Join(tmpDir, "id_ed25519_sk_rk")
	pubContent := "sk-ssh-ed25519@openssh.com AAAAGnNrLXNzaC1lZDI1NTE5QG9wZW5zc2guY29tAAAAIHF1N/wA46yJ34n/P7a0b5wK/zE8T6Z3XhFq9QvX3Z4KAAAACHNzaDpjb21t resident-fido-key\n"
	_ = os.WriteFile(fakePub, []byte(pubContent), 0644)
	_ = os.WriteFile(fakePriv, []byte("fake-handle"), 0600)

	parsed, err := ParsePublicKeyFile(fakePub)
	if err != nil {
		t.Fatalf("ParsePublicKeyFile failed: %v", err)
	}
	if !parsed.IsFIDO {
		t.Errorf("expected IsFIDO=true for resident key")
	}
}

func TestResolveBinaryAndEnvAndFIDOProviders(t *testing.T) {
	// 1. Test binary and env resolution
	bin, env := resolveBinaryAndEnv("ssh-keygen", "")
	if bin == "" {
		t.Errorf("expected non-empty binary path")
	}
	if len(env) == 0 {
		t.Errorf("expected non-empty environment")
	}

	// Verify that SSH_SK_HELPER is present in env if helper is available
	hasHelper := false
	for _, e := range env {
		if strings.HasPrefix(e, "SSH_SK_HELPER=") {
			hasHelper = true
			break
		}
	}
	t.Logf("resolveBinaryAndEnv returned bin=%s, hasSSH_SK_HELPER=%v", bin, hasHelper)

	// 2. Test FindStandardFIDOProviders
	fidoProviders := FindStandardFIDOProviders()
	t.Logf("Discovered standard FIDO providers on system: %v", fidoProviders)
}

func TestBuildKeyGenShellCmd(t *testing.T) {
	tmpDir := t.TempDir()

	opts := KeyGenOptions{
		Type:           "ed25519-sk",
		Filename:       "id_sk_test",
		Comment:        "test@example.com",
		Passphrase:     "",
		Resident:       true,
		VerifyRequired: true,
		Provider:       "/usr/lib/custom-fido.so",
		KeyDir:         tmpDir,
	}

	cmd, err := BuildKeyGenShellCmd(opts, "")
	if err != nil {
		t.Fatalf("BuildKeyGenShellCmd failed: %v", err)
	}
	if cmd == nil {
		t.Fatalf("expected non-nil cmd")
	}
	if cmd.Path == "" {
		t.Fatalf("expected non-empty command path")
	}

	args := strings.Join(cmd.Args, " ")
	if !strings.Contains(args, "-t ed25519-sk") {
		t.Errorf("expected -t ed25519-sk in args, got: %s", args)
	}
	if !strings.Contains(args, "-f "+filepath.Join(tmpDir, "id_sk_test")) {
		t.Errorf("expected -f with target path in args, got: %s", args)
	}
	if !strings.Contains(args, "-C test@example.com") {
		t.Errorf("expected -C comment in args, got: %s", args)
	}
	if !strings.Contains(args, "-O resident") {
		t.Errorf("expected -O resident in args, got: %s", args)
	}
	if !strings.Contains(args, "-O verify-required") {
		t.Errorf("expected -O verify-required in args, got: %s", args)
	}
	if !strings.Contains(args, "-w /usr/lib/custom-fido.so") {
		t.Errorf("expected -w provider in args, got: %s", args)
	}
	if cmd.Dir != tmpDir {
		t.Errorf("expected cmd.Dir %q, got %q", tmpDir, cmd.Dir)
	}
	if cmd.Stdin != os.Stdin || cmd.Stdout != os.Stdout || cmd.Stderr != os.Stderr {
		t.Errorf("expected Stdin, Stdout, Stderr to be hooked to OS standard handles")
	}

	// Verify that a nonexistent key dir creation succeeds and cmd is built for absolute filename paths
	opts2 := KeyGenOptions{
		Type:     "ecdsa-sk",
		Filename: filepath.Join(tmpDir, "abs_sk_key"),
		KeyDir:   tmpDir,
	}
	cmd2, err := BuildKeyGenShellCmd(opts2, "")
	if err != nil {
		t.Fatalf("BuildKeyGenShellCmd (absolute) failed: %v", err)
	}
	args2 := strings.Join(cmd2.Args, " ")
	if !strings.Contains(args2, "-f "+filepath.Join(tmpDir, "abs_sk_key")) {
		t.Errorf("expected absolute -f path in args, got: %s", args2)
	}
	if !strings.Contains(args2, "-t ecdsa-sk") {
		t.Errorf("expected -t ecdsa-sk in args, got: %s", args2)
	}
}
