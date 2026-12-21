package ping

import (
	"testing"
	"time"
)

func TestFormatIP(t *testing.T) {
	for in, want := range map[string]string{
		"192.168.0.1":              "192.168.0.1",
		"192.0.1":                  "",
		"[192.0.1.1] ":             "192.0.1.1",
		"[2002:ac1f:91c5:1::bd59]": "[2002:ac1f:91c5:1::bd59]",
		"2002:ac1f:91c5:1:":        "",
		"2002:ac1f:91c5:1::bd59 ":  "[2002:ac1f:91c5:1::bd59]",
	} {
		if got, err := FormatIP(in); got != want || (err != nil) != (want == "") {
			t.Errorf("FormatIP(%q) = %q, %v, want %q", in, got, err, want)
		}
	}
}

func TestParseDuration(t *testing.T) {
	for in, want := range map[string]time.Duration{
		"500":  500 * time.Millisecond,
		"1.5s": 1500 * time.Millisecond,
		"1m2s": 62 * time.Second,
		"0":    0,
	} {
		if got, err := ParseDuration(in); got != want || err != nil {
			t.Errorf("ParseDuration(%q) = %v, %v, want %v", in, got, err, want)
		}
	}
	for _, in := range []string{"", "1.5", "10sec", "9223372036854775807"} {
		if _, err := ParseDuration(in); err == nil {
			t.Errorf("accepted invalid duration %q", in)
		}
	}
}

func TestParseAddress(t *testing.T) {
	for in, want := range map[string]string{
		"example.com":              "tcp://example.com",
		"127.0.0.1:8080":           "tcp://127.0.0.1:8080",
		"2603:1040:401:5::1a":      "tcp://[2603:1040:401:5::1a]",
		"::1":                      "tcp://[::1]",
		"::ffff:127.0.0.1":         "tcp://[::ffff:127.0.0.1]",
		"fe80::1%eth0":             "tcp://[fe80::1%25eth0]",
		"[::1]:443":                "tcp://[::1]:443",
		"https://[::1]/health?q=1": "https://[::1]/health?q=1",
	} {
		if got, err := ParseAddress(in); err != nil || got.String() != want {
			t.Errorf("ParseAddress(%q) = %v, %v, want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "http://", ":80", "tcp://::1:443", "[::1", "host:", "host:abc"} {
		if _, err := ParseAddress(in); err == nil {
			t.Errorf("accepted invalid address %q", in)
		}
	}
}
