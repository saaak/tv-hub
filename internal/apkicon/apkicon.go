// Package apkicon extracts a launcher icon bitmap from a local APK file.
// It parses resources.arsc / AndroidManifest.xml with avast/apkparser and
// rasterizes Android vector drawables when the launcher icon is a vector.
package apkicon

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"image"
	"image/png"
	"sort"
	"strconv"
	"strings"

	"github.com/avast/apkparser"
	"github.com/srwiley/oksvg"
	"github.com/srwiley/rasterx"
)

const (
	maxIconBytes  = 8 << 20
	iconRenderDim = 192
)

type manifestCapture struct {
	iconPath      string
	roundIconPath string
}

func (c *manifestCapture) EncodeToken(tok xml.Token) error {
	se, ok := tok.(xml.StartElement)
	if !ok || se.Name.Local != "application" {
		return nil
	}
	for _, a := range se.Attr {
		switch a.Name.Local {
		case "icon":
			if c.iconPath == "" {
				c.iconPath = a.Value
			}
		case "roundIcon":
			if c.roundIconPath == "" {
				c.roundIconPath = a.Value
			}
		}
	}
	return nil
}

func (c *manifestCapture) Flush() error { return nil }

type xmlRef struct {
	Element string
	Attr    string
	Value   string
}

type xmlInfoCapture struct {
	Root string
	Refs []xmlRef
}

func (c *xmlInfoCapture) EncodeToken(tok xml.Token) error {
	se, ok := tok.(xml.StartElement)
	if !ok {
		return nil
	}
	if c.Root == "" {
		c.Root = se.Name.Local
	}
	for _, a := range se.Attr {
		v := strings.TrimSpace(a.Value)
		if strings.HasPrefix(v, "res/") {
			c.Refs = append(c.Refs, xmlRef{Element: se.Name.Local, Attr: a.Name.Local, Value: v})
		}
	}
	return nil
}

func (c *xmlInfoCapture) Flush() error { return nil }

// Extract returns the raw bytes of the launcher icon (usually PNG) found in
// the APK. Bitmap icons are returned as-is; vector drawables are rasterized.
func Extract(apkPath string) ([]byte, error) {
	zr, err := apkparser.OpenZip(apkPath)
	if err != nil {
		return nil, fmt.Errorf("打开 APK 失败: %w", err)
	}
	defer zr.Close()

	resources, resErr := loadResources(zr)
	cap := &manifestCapture{}
	manifestErr := parseXMLFile(zr, "AndroidManifest.xml", cap, resources)
	if resErr != nil && manifestErr != nil {
		return nil, fmt.Errorf("解析 APK 清单失败: %v / %v", resErr, manifestErr)
	}

	for _, p := range []string{cap.iconPath, cap.roundIconPath} {
		if data, err := readIconTarget(zr, resources, p, 0); err == nil {
			return data, nil
		}
	}
	if data, ok := fallbackIcon(zr); ok {
		return data, nil
	}
	if manifestErr != nil {
		return nil, fmt.Errorf("读取应用图标失败: %w", manifestErr)
	}
	return nil, errors.New("APK 里没有找到可用的应用图标")
}

func loadResources(zr *apkparser.ZipReader) (*apkparser.ResourceTable, error) {
	f := zr.File["resources.arsc"]
	if f == nil {
		return nil, errors.New("APK 缺少 resources.arsc")
	}
	data, err := f.ReadAll(64 << 20)
	if err != nil {
		return nil, err
	}
	return apkparser.ParseResourceTable(bytes.NewReader(data))
}

func parseXMLFile(zr *apkparser.ZipReader, name string, enc apkparser.ManifestEncoder, resources *apkparser.ResourceTable) error {
	f := zr.File[name]
	if f == nil {
		return fmt.Errorf("APK 中找不到 %s", name)
	}
	if err := f.Open(); err != nil {
		return err
	}
	defer f.Close()
	return apkparser.ParseXml(f, enc, resources)
}

// readIconTarget resolves one manifest/adaptive-icon value: a PNG path, or an
// XML file (vector, adaptive icon, layer list) that may reference other files.
func readIconTarget(zr *apkparser.ZipReader, resources *apkparser.ResourceTable, rawPath string, depth int) ([]byte, error) {
	if depth > 5 {
		return nil, errors.New("图标资源引用层级过深")
	}
	p := strings.TrimPrefix(strings.TrimSpace(rawPath), "/")
	if p == "" || strings.HasPrefix(p, "@") {
		return nil, errors.New("没有图标资源路径")
	}
	lower := strings.ToLower(p)
	if strings.HasSuffix(lower, ".png") {
		data, ok := readIconFile(zr, p)
		if !ok {
			return nil, fmt.Errorf("APK 中找不到图标文件 %s", p)
		}
		return data, nil
	}
	if !strings.HasSuffix(lower, ".xml") {
		return nil, fmt.Errorf("不支持的图标资源类型: %s", p)
	}

	info := &xmlInfoCapture{}
	if err := parseXMLFile(zr, p, info, resources); err != nil {
		return nil, err
	}
	if info.Root == "vector" {
		svg, err := vectorXMLToSVG(zr, resources, p)
		if err != nil {
			return nil, err
		}
		return renderSVG(svg)
	}

	// Adaptive icons and layer lists reference child drawables. Prefer the
	// foreground layer, then background, then anything else.
	sort.SliceStable(info.Refs, func(i, j int) bool {
		return refPriority(info.Refs[i]) < refPriority(info.Refs[j])
	})
	for _, ref := range info.Refs {
		if !strings.HasSuffix(strings.ToLower(ref.Value), ".png") {
			continue
		}
		if data, ok := readIconFile(zr, strings.TrimPrefix(ref.Value, "/")); ok {
			return data, nil
		}
	}
	for _, ref := range info.Refs {
		if !strings.HasSuffix(strings.ToLower(ref.Value), ".xml") {
			continue
		}
		if data, err := readIconTarget(zr, resources, ref.Value, depth+1); err == nil {
			return data, nil
		}
	}
	return nil, fmt.Errorf("图标 XML %s 里没有可用的位图或矢量图标", p)
}

func refPriority(r xmlRef) int {
	switch strings.ToLower(r.Element) {
	case "foreground":
		return 0
	case "background":
		return 1
	case "monochrome":
		return 2
	default:
		return 3
	}
}

func readIconFile(zr *apkparser.ZipReader, p string) ([]byte, bool) {
	p = strings.TrimPrefix(strings.TrimSpace(p), "/")
	if p == "" {
		return nil, false
	}
	if !strings.HasSuffix(strings.ToLower(p), ".png") {
		return nil, false
	}
	f := zr.File[p]
	if f == nil {
		return nil, false
	}
	data, err := f.ReadAll(maxIconBytes)
	if err != nil || len(data) == 0 {
		return nil, false
	}
	return data, true
}

func fallbackIcon(zr *apkparser.ZipReader) ([]byte, bool) {
	var best *apkparser.ZipReaderFile
	var bestSize uint64
	for name, f := range zr.File {
		lower := strings.ToLower(name)
		if !strings.HasSuffix(lower, ".png") {
			continue
		}
		if !strings.Contains(lower, "launcher") && !strings.Contains(lower, "icon") {
			continue
		}
		if h := f.ZipHeader(); h != nil && h.UncompressedSize64 > bestSize {
			bestSize = h.UncompressedSize64
			best = f
		}
	}
	if best == nil {
		return nil, false
	}
	data, err := best.ReadAll(maxIconBytes)
	if err != nil || len(data) == 0 {
		return nil, false
	}
	return data, true
}

/* ---------------- vector drawable -> SVG -> PNG ---------------- */

type svgBuilder struct {
	buf       strings.Builder
	stack     []string
	skipDepth int
}

func (b *svgBuilder) EncodeToken(tok xml.Token) error {
	switch t := tok.(type) {
	case xml.StartElement:
		if b.skipDepth > 0 {
			b.skipDepth++
			return nil
		}
		attrs := attrMap(t.Attr)
		switch t.Name.Local {
		case "vector":
			w := floatAttr(attrs, "viewportWidth", 24)
			h := floatAttr(attrs, "viewportHeight", 24)
			if w <= 0 || h <= 0 {
				return errors.New("vector 图标缺少 viewport")
			}
			fmt.Fprintf(&b.buf, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %s %s">`,
				fmtNum(w), fmtNum(h))
			b.stack = append(b.stack, "svg")
		case "group":
			transform := groupTransform(attrs)
			opacity := ""
			if a, ok := attrs["alpha"]; ok && a != "" {
				if v := parseNum(a); v >= 0 && v < 0.999 {
					opacity = fmt.Sprintf(` opacity="%s"`, fmtNum(v))
				}
			}
			if transform != "" {
				fmt.Fprintf(&b.buf, `<g transform="%s"%s>`, transform, opacity)
			} else {
				fmt.Fprintf(&b.buf, `<g%s>`, opacity)
			}
			b.stack = append(b.stack, "g")
		case "path":
			b.writePath(attrs)
		default:
			// Gradients, clip paths and other constructs are not needed for
			// most launcher icons; skip them without failing the whole icon.
			b.skipDepth = 1
		}
	case xml.EndElement:
		if b.skipDepth > 0 {
			b.skipDepth--
			return nil
		}
		if len(b.stack) > 0 {
			tag := b.stack[len(b.stack)-1]
			b.stack = b.stack[:len(b.stack)-1]
			b.buf.WriteString("</" + tag + ">")
		}
	}
	return nil
}

func (b *svgBuilder) Flush() error { return nil }

func (b *svgBuilder) writePath(attrs map[string]string) {
	d := strings.TrimSpace(attrs["pathData"])
	if d == "" {
		return
	}
	var parts []string
	parts = append(parts, `d="`+escapeAttr(d)+`"`)

	if raw, ok := attrs["fillColor"]; ok {
		if color, alpha, ok := androidColor(raw); ok {
			parts = append(parts, `fill="`+color+`"`)
			alpha *= parseAlpha(attrs["fillAlpha"])
			if alpha < 0.999 {
				parts = append(parts, `fill-opacity="`+fmtNum(alpha)+`"`)
			}
		} else {
			parts = append(parts, `fill="none"`)
		}
	} else {
		parts = append(parts, `fill="none"`)
	}
	if raw, ok := attrs["strokeColor"]; ok && raw != "" {
		if color, alpha, ok := androidColor(raw); ok {
			parts = append(parts, `stroke="`+color+`"`)
			alpha *= parseAlpha(attrs["strokeAlpha"])
			if alpha < 0.999 {
				parts = append(parts, `stroke-opacity="`+fmtNum(alpha)+`"`)
			}
			sw := floatAttr(attrs, "strokeWidth", 1)
			if sw <= 0 {
				sw = 1
			}
			parts = append(parts, `stroke-width="`+fmtNum(sw)+`"`)
			if capStyle := lineCap(attrs["strokeLineCap"]); capStyle != "" {
				parts = append(parts, `stroke-linecap="`+capStyle+`"`)
			}
			if joinStyle := lineJoin(attrs["strokeLineJoin"]); joinStyle != "" {
				parts = append(parts, `stroke-linejoin="`+joinStyle+`"`)
			}
		}
	}
	if ft := strings.ToLower(strings.TrimSpace(attrs["fillType"])); ft == "1" || ft == "evenodd" {
		parts = append(parts, `fill-rule="evenodd"`)
	}
	b.buf.WriteString("<path " + strings.Join(parts, " ") + "/>")
}

func lineCap(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "round":
		return "round"
	case "2", "square":
		return "square"
	default:
		return ""
	}
}

func lineJoin(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "round":
		return "round"
	case "2", "bevel":
		return "bevel"
	default:
		return ""
	}
}

func groupTransform(attrs map[string]string) string {
	tx := floatAttr(attrs, "translateX", 0)
	ty := floatAttr(attrs, "translateY", 0)
	px := floatAttr(attrs, "pivotX", 0)
	py := floatAttr(attrs, "pivotY", 0)
	rot := floatAttr(attrs, "rotation", 0)
	sx := floatAttr(attrs, "scaleX", 1)
	sy := floatAttr(attrs, "scaleY", 1)
	if tx == 0 && ty == 0 && rot == 0 && sx == 1 && sy == 1 {
		return ""
	}
	return fmt.Sprintf("translate(%s,%s) translate(%s,%s) rotate(%s) scale(%s,%s) translate(%s,%s)",
		fmtNum(tx), fmtNum(ty), fmtNum(px), fmtNum(py), fmtNum(rot), fmtNum(sx), fmtNum(sy), fmtNum(-px), fmtNum(-py))
}

func vectorXMLToSVG(zr *apkparser.ZipReader, resources *apkparser.ResourceTable, xmlPath string) (string, error) {
	b := &svgBuilder{}
	if err := parseXMLFile(zr, xmlPath, b, resources); err != nil {
		return "", err
	}
	svg := b.buf.String()
	if !strings.Contains(svg, "<path") {
		return "", errors.New("vector 图标里没有可渲染的 path")
	}
	return svg, nil
}

func renderSVG(svg string) ([]byte, error) {
	icon, err := oksvg.ReadIconStream(strings.NewReader(svg), oksvg.WarnErrorMode)
	if err != nil {
		return nil, fmt.Errorf("解析矢量图标失败: %w", err)
	}
	size := iconRenderDim
	icon.SetTarget(0, 0, float64(size), float64(size))
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	raster := rasterx.NewDasher(size, size, rasterx.NewScannerGV(size, size, img, img.Bounds()))
	icon.Draw(raster, 1)
	empty := true
	for i := 3; i < len(img.Pix); i += 4 {
		if img.Pix[i] != 0 {
			empty = false
			break
		}
	}
	if empty {
		return nil, errors.New("矢量图标渲染结果为空")
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

/* ---------------- attribute helpers ---------------- */

func attrMap(attrs []xml.Attr) map[string]string {
	m := make(map[string]string, len(attrs))
	for _, a := range attrs {
		m[a.Name.Local] = a.Value
	}
	return m
}

func floatAttr(attrs map[string]string, key string, def float64) float64 {
	v, ok := attrs[key]
	if !ok || strings.TrimSpace(v) == "" {
		return def
	}
	return parseNum(v)
}

func parseAlpha(v string) float64 {
	if strings.TrimSpace(v) == "" {
		return 1
	}
	f := parseNum(v)
	if f < 0 {
		return 0
	}
	if f > 1 {
		return 1
	}
	return f
}

func parseNum(s string) float64 {
	s = strings.TrimSpace(s)
	for i, r := range s {
		if (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '+' || r == 'e' || r == 'E' {
			continue
		}
		s = s[:i]
		break
	}
	v, _ := strconv.ParseFloat(s, 64)
	return v
}

func fmtNum(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64)
}

// androidColor accepts either a decimal ARGB integer emitted for binary XML
// color attributes or a #RRGGBB / #AARRGGBB string.
func androidColor(v string) (string, float64, bool) {
	v = strings.TrimSpace(v)
	if v == "" || strings.EqualFold(v, "null") {
		return "", 1, false
	}
	if strings.HasPrefix(v, "#") {
		h := strings.TrimPrefix(v, "#")
		switch len(h) {
		case 3:
			h = string([]byte{h[0], h[0], h[1], h[1], h[2], h[2]})
		case 4:
			h = string([]byte{h[0], h[0], h[1], h[1], h[2], h[2], h[3], h[3]})
		}
		if len(h) == 6 {
			if _, err := strconv.ParseUint(h, 16, 32); err == nil {
				return "#" + strings.ToLower(h), 1, true
			}
		}
		if len(h) == 8 {
			if _, err := strconv.ParseUint(h, 16, 64); err == nil {
				a, _ := strconv.ParseUint(h[:2], 16, 8)
				return "#" + strings.ToLower(h[2:]), float64(a) / 255, true
			}
		}
		return "", 1, false
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return "", 1, false
	}
	u := uint32(n)
	a := float64(u>>24) / 255
	return fmt.Sprintf("#%02x%02x%02x", byte(u>>16), byte(u>>8), byte(u)), a, true
}

func escapeAttr(s string) string {
	s = strings.ReplaceAll(s, "&", "&amp;")
	s = strings.ReplaceAll(s, `"`, "&quot;")
	s = strings.ReplaceAll(s, "<", "&lt;")
	s = strings.ReplaceAll(s, ">", "&gt;")
	return s
}
