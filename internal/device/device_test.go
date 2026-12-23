package device

import "testing"

const sampleDump = `Activity Resolver Table:
  Non-Data Actions:
      android.intent.action.MAIN:
        1234abc com.example.tv/.MainActivity filter 5678

Packages:
  Package [com.example.tv] (a1b2c3):
    userId=10123
    pkg=Package{4d5e6f com.example.tv}
    codePath=/data/app/~~abc/com.example.tv-xyz==/base.apk
    resourcePath=/data/app/~~abc/com.example.tv-xyz==/base.apk
    versionCode=202 minSdk=21 targetSdk=33
    versionName=2.0.2
    splits=[base]
    apkSigningVersion=2
    flags=[ HAS_CODE ALLOW_CLEAR_USER_DATA ALLOW_BACKUP ]
    pkgFlags=[ HAS_CODE ALLOW_CLEAR_USER_DATA ALLOW_BACKUP ]
    firstInstallTime=2024-01-01 10:00:00
    lastUpdateTime=2025-01-02 11:00:00

  Package [com.example.system] (ff00):
    userId=1000
    codePath=/system/priv-app/SystemApp/SystemApp.apk
    versionCode=34
    versionName=3.4
    flags=[ SYSTEM HAS_CODE ]
    pkgFlags=[ SYSTEM HAS_CODE ]

  Package [com.example.updatedsystem] (ee11):
    codePath=/data/app/~~x/com.example.updatedsystem/base.apk
    versionCode=35
    versionName=3.5
    flags=[ SYSTEM UPDATED_SYSTEM_APP HAS_CODE ]
`

func TestParsePackagesDump(t *testing.T) {
	apps := ParsePackagesDump(sampleDump)
	if len(apps) != 3 {
		t.Fatalf("got %d packages: %+v", len(apps), apps)
	}
	byPkg := map[string]InstalledApp{}
	for _, a := range apps {
		byPkg[a.Package] = a
	}
	tv := byPkg["com.example.tv"]
	if tv.VersionCode != "202" || tv.VersionName != "2.0.2" || tv.IsSystem {
		t.Errorf("unexpected tv app: %+v", tv)
	}
	sys := byPkg["com.example.system"]
	if !sys.IsSystem || sys.VersionCode != "34" || sys.VersionName != "3.4" {
		t.Errorf("unexpected system app: %+v", sys)
	}
	upd := byPkg["com.example.updatedsystem"]
	if !upd.IsSystem || upd.VersionName != "3.5" {
		t.Errorf("unexpected updated system app: %+v", upd)
	}
}

func TestParsePackageList(t *testing.T) {
	apps := parsePackageList("package:com.a\npackage:com.b\n")
	if len(apps) != 2 || apps[1].Package != "com.b" {
		t.Fatalf("got %+v", apps)
	}
}
