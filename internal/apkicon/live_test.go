package apkicon

import (
	"bytes"
	"os"
	"testing"
)

func TestExtractLive(t *testing.T) {
	apk := os.Getenv("APK")
	if apk == "" {
		t.Skip("set APK=/path/to/app.apk to run")
	}
	data, err := Extract(apk)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("icon bytes=%d png=%v", len(data), bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")))
	if len(data) < 100 {
		t.Fatalf("icon too small: %d", len(data))
	}
	if err := os.WriteFile("/tmp/extracted-icon.png", data, 0o644); err != nil {
		t.Fatal(err)
	}
}
