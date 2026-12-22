package demo

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestIRCDemoEngine(t *testing.T) {
	eng := NewEngine()
	raw := eng.DispatchJSON(`{"nick":"taken","commands":"/join #systems\nhello irc\n/me ships code"}`)
	var res Response
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if res.CurrentNick != "taken_1" || res.PongsSent != 1 || len(res.Channels) != 1 {
		t.Fatalf("unexpected IRC session state: nick=%s pongs=%d ch=%+v", res.CurrentNick, res.PongsSent, res.Channels)
	}
	if !strings.Contains(res.WireTrace, "ACTION ships code") {
		t.Fatalf("expected CTCP ACTION in wire trace:\n%s", res.WireTrace)
	}

	var buf bytes.Buffer
	if err := RunCLI(&buf); err != nil {
		t.Fatalf("RunCLI: %v", err)
	}
	if !strings.Contains(buf.String(), "taken_1") {
		t.Fatalf("expected nick collision fallback in CLI output")
	}
}
