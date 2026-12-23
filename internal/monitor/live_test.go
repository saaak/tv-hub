package monitor

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"testing"
	"time"

	"apphub/internal/adb"
	"apphub/internal/ai"
	"apphub/internal/config"
	"apphub/internal/device"
	"apphub/internal/github"
	"apphub/internal/store"
)

func TestLiveCheck(t *testing.T) {
	if os.Getenv("LIVE") == "" {
		t.Skip("set LIVE=1 to run")
	}
	dir := t.TempDir()
	st, err := store.Open(dir + "/db.sqlite")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	d, err := st.EnsureDevice("test", "192.0.2.1:5555")
	if err != nil {
		t.Fatal(err)
	}
	info := device.Info{Model: "TestTV", AndroidVersion: "9", SDKVersion: "28", PrimaryABI: "arm64-v8a", ABIList: []string{"arm64-v8a", "armeabi-v7a"}}
	b, _ := json.Marshal(info)
	if err := st.SaveDeviceInfo(d.ID, string(b)); err != nil {
		t.Fatal(err)
	}
	if err := st.SyncDeviceApps(d.ID, []store.AppSnapshot{{Package: "com.v2ray.ang", VersionName: "1.9.0", VersionCode: "1"}}); err != nil {
		t.Fatal(err)
	}
	apps, _ := st.ListApps(d.ID)
	appID := apps[0].ID
	if _, err := st.UpdateAppConfig(appID, true, "2dust/v2rayNG", false, false, ""); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Storage: config.StorageConfig{DownloadsDir: dir + "/dl"}}
	proxy := func() string { return "" }
	eng := New(&cfg, st, adb.New("adb", 10*time.Second, 60*time.Second, slog.Default()),
		github.New(proxy, 30*time.Second, slog.Default()), ai.New(proxy, slog.Default()), slog.Default())
	got, err := eng.CheckApp(context.Background(), appID)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("status=%s latest=%s asset=%s reason=%s", got.CheckStatus, got.LatestTag, got.LatestAsset, got.SelectionReason)
	if got.LatestTag == "" || got.LatestAsset == "" {
		t.Fatalf("no asset selected: %+v", got)
	}
}
