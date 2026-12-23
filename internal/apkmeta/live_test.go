package apkmeta

import (
	"os"
	"testing"
)

func TestPackageNameLive(t *testing.T) {
	apk := os.Getenv("APK")
	if apk == "" {
		t.Skip("set APK=/path/to/app.apk to run")
	}
	pkg, err := PackageName(apk)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("package=%s", pkg)
	if pkg == "" {
		t.Fatal("empty package name")
	}
}
