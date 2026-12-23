// Package apkmeta reads basic package metadata from a local APK file.
package apkmeta

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"strings"

	"github.com/avast/apkparser"
)

type manifestCapture struct {
	Package string
}

func (c *manifestCapture) EncodeToken(tok xml.Token) error {
	se, ok := tok.(xml.StartElement)
	if !ok || se.Name.Local != "manifest" {
		return nil
	}
	for _, a := range se.Attr {
		if a.Name.Local == "package" && c.Package == "" {
			c.Package = strings.TrimSpace(a.Value)
		}
	}
	return nil
}

func (c *manifestCapture) Flush() error { return nil }

// PackageName returns the Android package name declared in AndroidManifest.xml.
func PackageName(apkPath string) (string, error) {
	zr, err := apkparser.OpenZip(apkPath)
	if err != nil {
		return "", fmt.Errorf("打开 APK 失败: %w", err)
	}
	defer zr.Close()

	var resources *apkparser.ResourceTable
	if f := zr.File["resources.arsc"]; f != nil {
		if data, err := f.ReadAll(64 << 20); err == nil {
			resources, _ = apkparser.ParseResourceTable(bytes.NewReader(data))
		}
	}
	f := zr.File["AndroidManifest.xml"]
	if f == nil {
		return "", errors.New("APK 中缺少 AndroidManifest.xml")
	}
	if err := f.Open(); err != nil {
		return "", err
	}
	defer f.Close()
	cap := &manifestCapture{}
	if err := apkparser.ParseXml(f, cap, resources); err != nil {
		return "", fmt.Errorf("解析 AndroidManifest.xml 失败: %w", err)
	}
	if cap.Package == "" {
		return "", errors.New("AndroidManifest.xml 中没有 package 属性")
	}
	return cap.Package, nil
}
