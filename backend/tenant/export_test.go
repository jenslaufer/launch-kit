package tenant

// export_test.go exposes unexported internals to the external tenant_test
// package for tests. These symbols exist only in the test binary and never ship
// in the production build.

// SetEncryptionKeyForTest sets the global SMTP/export encryption key without the
// length validation of the public SetEncryptionKey. ClearEncryptionKeyForTest
// resets it so tests that assume a keyless instance are unaffected by ordering.
func SetEncryptionKeyForTest(key []byte) { encryptionKey = key }

// ClearEncryptionKeyForTest disables encryption again.
func ClearEncryptionKeyForTest() { encryptionKey = nil }

// SealExportSecretForTest and UnsealExportSecretForTest expose the seal helpers.
func SealExportSecretForTest(plain string) (string, error) {
	return sealExportSecret(sealSMTPPassword, plain)
}
func UnsealExportSecretForTest(sealed string) (string, error) {
	return unsealExportSecret(sealSMTPPassword, sealed)
}

// ExportSealPrefix is the marker prepended to sealed export secrets.
const ExportSealPrefix = exportSealPrefix
