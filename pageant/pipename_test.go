package pageant

import "testing"

func TestCapiStringHash(t *testing.T) {
	// "Pageant" in the zero padded 16 byte block PuTTY hashes, here without CryptProtectMemory.
	// The expected value is sha256(00000010 || block), computed outside of Go.
	block := make([]byte, 16)
	copy(block, "Pageant")

	const want = "2e9e7389b30cd8240bf15518e9a228d6537dc38d64b2070a189ca2fe5452d492"
	if got := capiStringHash(block); got != want {
		t.Errorf("capiStringHash() = %s, want %s", got, want)
	}
}

func TestPipeName(t *testing.T) {
	const want = `\\.\pipe\pageant.jane.0123`
	if got := pipeName("jane", "0123"); got != want {
		t.Errorf("pipeName() = %s, want %s", got, want)
	}
}

func TestPrincipalUser(t *testing.T) {
	tests := []struct{ principal, want string }{
		{"jane.doe@example.com", "jane.doe"},
		{"jane", "jane"},
		{"jane@first@second", "jane"},
		{"@example.com", ""},
		{"", ""},
	}
	for _, tt := range tests {
		if got := string(principalUser([]byte(tt.principal))); got != tt.want {
			t.Errorf("principalUser(%q) = %q, want %q", tt.principal, got, tt.want)
		}
	}
}
