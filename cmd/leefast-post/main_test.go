package main

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLIVersionHelpAndLocalWorkflow(t *testing.T) {
	t.Setenv("LEEFAST_POST_HOME", t.TempDir())

	// version
	var out, errBuf bytes.Buffer
	if code := run([]string{"version"}, strings.NewReader(""), &out, &errBuf); code != 0 {
		t.Fatalf("version exit %d: %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "leefast-post") {
		t.Fatalf("unexpected version output: %s", out.String())
	}

	// --help output includes core commands
	out.Reset()
	errBuf.Reset()
	if code := run([]string{"--help"}, strings.NewReader(""), &out, &errBuf); code != 0 {
		t.Fatalf("help exit %d", code)
	}
	for _, want := range []string{"auth", "channels", "draft", "schedule", "publish", "daemon", "media", "mcp"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("--help missing command %q", want)
		}
	}

	// channels add + list
	out.Reset()
	errBuf.Reset()
	if code := run([]string{"channels", "add", "--provider", "sandbox", "--name", "Preview"}, strings.NewReader(""), &out, &errBuf); code != 0 {
		t.Fatalf("channels add failed (%d): %s", code, errBuf.String())
	}

	// dry-run publish
	out.Reset()
	errBuf.Reset()
	if code := run([]string{"publish", "--local", "--dry-run", "--text", "Hello world!"}, strings.NewReader(""), &out, &errBuf); code != 0 {
		t.Fatalf("publish --dry-run failed (%d): %s", code, errBuf.String())
	}

	// draft + schedule + daemon --once
	out.Reset()
	errBuf.Reset()
	if code := run([]string{"draft", "--local", "--text", "Saved draft"}, strings.NewReader(""), &out, &errBuf); code != 0 {
		t.Fatalf("draft failed (%d): %s", code, errBuf.String())
	}
	out.Reset()
	errBuf.Reset()
	if code := run([]string{"schedule", "--local", "--exact", "--at", "2020-01-01T00:00:00Z", "--text", "Scheduled sandbox"}, strings.NewReader(""), &out, &errBuf); code != 0 {
		t.Fatalf("schedule failed (%d): %s", code, errBuf.String())
	}
	out.Reset()
	errBuf.Reset()
	if code := run([]string{"daemon", "--once"}, strings.NewReader(""), &out, &errBuf); code != 0 {
		t.Fatalf("daemon --once failed (%d): %s", code, errBuf.String())
	}

	// media check
	pngPath := filepath.Join(t.TempDir(), "card.png")
	var png bytes.Buffer
	png.Write([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
	_ = binary.Write(&png, binary.BigEndian, uint32(13))
	png.WriteString("IHDR")
	_ = binary.Write(&png, binary.BigEndian, uint32(1200))
	_ = binary.Write(&png, binary.BigEndian, uint32(630))
	png.Write([]byte{8, 2, 0, 0, 0, 0, 0, 0, 0})
	if err := os.WriteFile(pngPath, png.Bytes(), 0o600); err != nil {
		t.Fatalf("write png: %v", err)
	}
	out.Reset()
	errBuf.Reset()
	if code := run([]string{"media", "check", pngPath, "--providers", "x_byok,bluesky"}, strings.NewReader(""), &out, &errBuf); code != 0 {
		t.Fatalf("media check failed (%d): %s %s", code, out.String(), errBuf.String())
	}
}
