package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"
)

func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	os.Stdout = w
	defer func() { os.Stdout = old }()
	fn()
	if err := w.Close(); err != nil {
		t.Fatalf("close write end: %v", err)
	}
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("read pipe: %v", err)
	}
	if err := r.Close(); err != nil {
		t.Fatalf("close read end: %v", err)
	}
	return string(out)
}

func TestPrintJSONSanitizesControlBytes(t *testing.T) {
	t.Parallel()
	type payload struct {
		ChannelName string `json:"channel_name"`
		Author      string `json:"author"`
		Preview     string `json:"preview"`
		Clean       string `json:"clean"`
	}
	in := payload{
		ChannelName: "#eng\u009b2J",
		Author:      "alice\x7f",
		Preview:     "hi\x1b]52;c;WA==\x07",
		Clean:       "hello world",
	}
	out := captureStdout(t, func() { printJSON(in) })

	if !json.Valid([]byte(out)) {
		t.Fatalf("printJSON output is not valid JSON: %q", out)
	}
	for _, bad := range []struct {
		name string
		seq  []byte
	}{
		{"DEL", []byte{0x7f}},
		{"C1 U+009B", []byte{0xc2, 0x9b}},
		{"ESC", []byte{0x1b}},
		{"BEL", []byte{0x07}},
	} {
		if bytes.Contains([]byte(out), bad.seq) {
			t.Fatalf("printJSON output contains raw %s bytes: %q", bad.name, out)
		}
	}
	if !strings.Contains(out, `\u001b`) {
		t.Fatalf("printJSON output lost printable JSON escape \\u001b: %q", out)
	}
	if !strings.Contains(out, `\u0007`) {
		t.Fatalf("printJSON output lost printable JSON escape \\u0007: %q", out)
	}
	if !strings.Contains(out, "\n  \"channel_name\"") {
		t.Errorf("printJSON output lost indented formatting: %q", out)
	}

	var got payload
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("unmarshal output: %v", err)
	}
	if got.ChannelName != "#eng2J" {
		t.Errorf("ChannelName = %q, want %q", got.ChannelName, "#eng2J")
	}
	if got.Author != "alice" {
		t.Errorf("Author = %q, want %q", got.Author, "alice")
	}
	if got.Preview != "hi\x1b]52;c;WA==\x07" {
		t.Errorf("Preview = %q, want original C0 payload via JSON escapes", got.Preview)
	}
	if got.Clean != "hello world" {
		t.Errorf("Clean = %q, want %q", got.Clean, "hello world")
	}
}

func TestDesktopImportSummary(t *testing.T) {
	for _, tc := range []struct {
		checked, saved, failed int
		want                   string
	}{
		{4, 1, 2, "workspaces saved: 1, duplicates: 1, failed checks: 2"},
		{1, 1, 0, "workspaces saved: 1, duplicates: 0, failed checks: 0"},
		{2, 0, 2, "workspaces saved: 0, duplicates: 0, failed checks: 2"},
	} {
		got := desktopImportSummary(tc.checked, tc.saved, tc.failed)
		if !strings.Contains(got, tc.want) || !strings.Contains(got, "slack-rex auth --curl") {
			t.Errorf("unexpected import summary %q", got)
		}
	}
}
