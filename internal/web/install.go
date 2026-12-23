package web

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

const maxAPKUploadBytes int64 = 1 << 30 // 1 GiB

var errAPKTooLarge = errors.New("APK 文件超过 1GB 上限")

type uploadInstallResult struct {
	OK         bool   `json:"ok"`
	Message    string `json:"message"`
	DeviceName string `json:"device_name"`
	Asset      string `json:"asset"`
	Bytes      int64  `json:"bytes"`
}

// installUpload accepts a multipart APK upload, installs it via ADB and
// removes the temporary file afterwards.
func (s *Server) installUpload(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, http.StatusBadRequest, "设备 id 无效")
		return
	}
	dev, err := s.st.GetDevice(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	uploadDir := filepath.Join(filepath.Dir(s.cfg.Storage.Path), "uploads")
	if err := os.MkdirAll(uploadDir, 0o755); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxAPKUploadBytes+(1<<20))
	path, filename, size, cleanup, err := saveAPKUpload(r, uploadDir)
	if cleanup != nil {
		defer cleanup()
	}
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.Is(err, errAPKTooLarge) || errors.As(err, &maxErr) {
			writeErr(w, http.StatusRequestEntityTooLarge, "APK 文件超过 1GB 上限")
			return
		}
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.engine.InstallAPKFile(r.Context(), dev.ID, path); err != nil {
		writeErr(w, http.StatusBadGateway, "安装失败: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, uploadInstallResult{
		OK: true, Message: "已安装 " + filename, DeviceName: dev.Name, Asset: filename, Bytes: size,
	})
}

func saveAPKUpload(r *http.Request, dir string) (path, filename string, size int64, cleanup func(), err error) {
	mr, err := r.MultipartReader()
	if err != nil {
		return "", "", 0, nil, fmt.Errorf("需要 multipart/form-data 上传: %w", err)
	}
	for {
		part, partErr := mr.NextPart()
		if errors.Is(partErr, io.EOF) {
			break
		}
		if partErr != nil {
			return "", "", 0, nil, partErr
		}
		if part.FormName() != "apk" {
			_ = part.Close()
			continue
		}
		name := filepath.Base(part.FileName())
		if name == "" || name == "." || name == "/" || !strings.HasSuffix(strings.ToLower(name), ".apk") {
			_ = part.Close()
			return "", "", 0, nil, errors.New("只能上传 .apk 文件")
		}
		tmp, err := os.CreateTemp(dir, "upload-*.apk")
		if err != nil {
			_ = part.Close()
			return "", "", 0, nil, err
		}
		tmpPath := tmp.Name()
		cleanupTmp := func() { _ = os.Remove(tmpPath) }
		n, copyErr := io.Copy(tmp, io.LimitReader(part, maxAPKUploadBytes+1))
		closeErr := tmp.Close()
		_ = part.Close()
		if copyErr != nil {
			cleanupTmp()
			return "", "", 0, nil, copyErr
		}
		if closeErr != nil {
			cleanupTmp()
			return "", "", 0, nil, closeErr
		}
		if n > maxAPKUploadBytes {
			cleanupTmp()
			return "", "", 0, nil, errAPKTooLarge
		}
		if n == 0 {
			cleanupTmp()
			return "", "", 0, nil, errors.New("上传的 APK 为空")
		}
		f, err := os.Open(tmpPath)
		if err != nil {
			cleanupTmp()
			return "", "", 0, nil, err
		}
		header := make([]byte, 4)
		_, readErr := io.ReadFull(f, header)
		_ = f.Close()
		if readErr != nil || !bytes.HasPrefix(header, []byte("PK\x03\x04")) {
			cleanupTmp()
			return "", "", 0, nil, errors.New("上传的文件不是有效的 APK（ZIP）")
		}
		return tmpPath, name, n, cleanupTmp, nil
	}
	return "", "", 0, nil, errors.New("上传内容里没有 apk 文件字段")
}

type githubInstallInput struct {
	Link        string `json:"link"`
	AssetFilter string `json:"asset_filter"`
	UseAI       bool   `json:"use_ai"`
	AutoUpdate  *bool  `json:"auto_update"`
}

// installFromGitHub installs the APK selected from a GitHub repo/release/asset
// link onto the requested device.
func (s *Server) installFromGitHub(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, http.StatusBadRequest, "设备 id 无效")
		return
	}
	if _, err := s.st.GetDevice(id); err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	var in githubInstallInput
	if err := decodeBody(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "请求格式错误: "+err.Error())
		return
	}
	link := strings.TrimSpace(in.Link)
	if link == "" {
		writeErr(w, http.StatusBadRequest, "请填写 GitHub 仓库或 Release 链接")
		return
	}
	autoUpdate := true
	if in.AutoUpdate != nil {
		autoUpdate = *in.AutoUpdate
	}
	res, err := s.engine.InstallFromGitHub(r.Context(), id, link,
		strings.TrimSpace(in.AssetFilter), in.UseAI, autoUpdate)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}
