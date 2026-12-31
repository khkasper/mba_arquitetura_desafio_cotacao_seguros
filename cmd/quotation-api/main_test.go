package main

import (
	"strings"
	"testing"
	"time"
)

func TestInvalidConfigFailsBeforeServing(t *testing.T) {
	_, err := loadStartupConfig(func(key string) string {
		if key == "PARTNER_TIMEOUT" {
			return "nope"
		}
		return ""
	})
	if err == nil {
		t.Fatal("invalid PARTNER_TIMEOUT was accepted")
	}
	if !strings.Contains(err.Error(), "invalid configuration") {
		t.Fatalf("error %q does not report invalid configuration", err)
	}
	if !strings.Contains(err.Error(), "PARTNER_TIMEOUT") {
		t.Fatalf("error %q does not name PARTNER_TIMEOUT", err)
	}
	if !strings.Contains(err.Error(), `"nope"`) {
		t.Fatalf("error %q does not include the received value", err)
	}
}

func TestFormatBootSecondsKeepsFractionalSeconds(t *testing.T) {
	cases := map[time.Duration]string{
		300 * time.Second:       "300s",
		1500 * time.Millisecond: "1.5s",
		500 * time.Millisecond:  "0.5s",
		50 * time.Millisecond:   "0.05s",
		2500 * time.Millisecond: "2.5s",
	}
	for d, want := range cases {
		if got := formatBootSeconds(d); got != want {
			t.Errorf("formatBootSeconds(%s)=%q, want %q", d, got, want)
		}
	}
}
