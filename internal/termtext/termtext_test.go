package termtext

import "testing"

func TestClean(t *testing.T) {
	tests := []struct {
		in    string
		limit int
		want  string
	}{
		{"plain", 10, "plain"},
		{"two\nlines\t here", 20, "two lines here"},
		{"\x1b[31mred\x1b[0m\a", 20, "[31mred[0m"},
		{"abc\u202edef", 20, "abcdef"},
		{"abcdefgh", 5, "abcd…"},
	}
	for _, tt := range tests {
		if got := Clean(tt.in, tt.limit); got != tt.want {
			t.Errorf("Clean(%q, %d) = %q, want %q", tt.in, tt.limit, got, tt.want)
		}
	}
}

func TestFormat(t *testing.T) {
	for in, want := range map[float64]string{0.25: "0.2ms", 412.3: "412ms", 1530: "1.53s", 90_000: "1m30s"} {
		if got := Millis(in); got != want {
			t.Errorf("Millis(%v) = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[int]string{0: "0", 999: "999", 1000: "1,000", 1234567: "1,234,567"} {
		if got := Count(in); got != want {
			t.Errorf("Count(%d) = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[int]string{12: "12B", 1536: "1.5KB", 3 << 20: "3.0MB"} {
		if got := Bytes(in); got != want {
			t.Errorf("Bytes(%d) = %q, want %q", in, got, want)
		}
	}
}
