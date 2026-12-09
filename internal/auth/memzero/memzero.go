package memzero

import (
	"crypto/subtle"
)

// Bytes securely zeroes the provided byte slice in memory.
func Bytes(b []byte) {
	if len(b) == 0 {
		return
	}
	// Zero out bytes
	for i := range b {
		b[i] = 0
	}
	// Subtle constant time byte comparison to prevent compiler dead code elimination
	subtle.ConstantTimeByteEq(b[0], 0)
}

// String clears the string pointer. Note that in Go, string data may reside in read-only
// memory segments (.rodata), so modifying string backing data via unsafe is unsafe.
// For sensitive data, use []byte or SecureBuffer.
func String(s *string) {
	if s == nil {
		return
	}
	*s = ""
}

// SecureBuffer holds sensitive data and provides safe wiping on Release/Destroy.
type SecureBuffer struct {
	data []byte
}

// NewSecureBuffer creates a new SecureBuffer wrapping a copy of the input.
func NewSecureBuffer(src []byte) *SecureBuffer {
	b := make([]byte, len(src))
	copy(b, src)
	return &SecureBuffer{data: b}
}

// NewSecureBufferFromString creates a new SecureBuffer wrapping a string copy.
func NewSecureBufferFromString(src string) *SecureBuffer {
	return NewSecureBuffer([]byte(src))
}

// Bytes returns the underlying byte slice.
func (sb *SecureBuffer) Bytes() []byte {
	if sb == nil {
		return nil
	}
	return sb.data
}

// String returns the string representation.
func (sb *SecureBuffer) String() string {
	if sb == nil || len(sb.data) == 0 {
		return ""
	}
	return string(sb.data)
}

// Destroy zeroes out the buffer memory.
func (sb *SecureBuffer) Destroy() {
	if sb == nil || sb.data == nil {
		return
	}
	Bytes(sb.data)
	sb.data = nil
}
