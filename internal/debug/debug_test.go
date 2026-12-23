package debug

import "testing"

func TestMessage(t *testing.T) {
	tests := []struct {
		message []byte
		want    string
	}{
		{nil, "0 bytes"},
		{[]byte{0, 0, 0, 0}, "4 bytes"},
		{[]byte{0, 0, 0, 7, 13, 's', 'e', 'c', 'r', 'e', 't'}, "type 13, 11 bytes"},
	}
	for _, tt := range tests {
		if got := Message(tt.message); got != tt.want {
			t.Errorf("Message(%v) = %q, want %q", tt.message, got, tt.want)
		}
	}
}
