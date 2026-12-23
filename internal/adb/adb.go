// Package adb wraps the adb command line for network debugging: pairing,
// connecting, shell commands and APK installation.
package adb

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"time"
)

type Client struct {
	binary         string
	timeout        time.Duration
	installTimeout time.Duration
	logger         *slog.Logger
}

func New(binary string, timeout, installTimeout time.Duration, logger *slog.Logger) *Client {
	if strings.TrimSpace(binary) == "" {
		binary = "adb"
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Client{binary: binary, timeout: timeout, installTimeout: installTimeout, logger: logger}
}

func (c *Client) run(ctx context.Context, timeout time.Duration, args ...string) (string, string, error) {
	if timeout <= 0 {
		timeout = c.timeout
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, c.binary, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	out := strings.TrimSpace(stdout.String())
	errOut := strings.TrimSpace(stderr.String())
	if runCtx.Err() == context.DeadlineExceeded {
		return out, errOut, fmt.Errorf("adb %s 超时（%s）", commandName(args), timeout)
	}
	if ctx.Err() != nil {
		return out, errOut, ctx.Err()
	}
	if err != nil {
		var execErr *exec.Error
		if errors.As(err, &execErr) && errors.Is(execErr.Err, exec.ErrNotFound) {
			return out, errOut, fmt.Errorf("找不到 adb 命令 %q，请确认镜像内安装了 android-tools", c.binary)
		}
		msg := errOut
		if msg == "" {
			msg = out
		}
		if msg == "" {
			msg = err.Error()
		}
		return out, errOut, fmt.Errorf("adb %s 失败: %s", commandName(args), short(msg, 400))
	}
	return out, errOut, nil
}

func commandName(args []string) string {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "-s" || a == "-t" {
			i++
			continue
		}
		if strings.HasPrefix(a, "-") {
			continue
		}
		return a
	}
	if len(args) > 0 {
		return args[0]
	}
	return ""
}

func short(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// Devices returns the adb state for every attached/paired device.
func (c *Client) Devices(ctx context.Context) (map[string]string, error) {
	out, _, err := c.run(ctx, c.timeout, "devices")
	if err != nil {
		return nil, err
	}
	return parseDevices(out), nil
}

func parseDevices(out string) map[string]string {
	res := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "List of devices") || strings.HasPrefix(line, "*") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		res[fields[0]] = fields[1]
	}
	return res
}

func (c *Client) State(ctx context.Context, serial string) (string, error) {
	devs, err := c.Devices(ctx)
	if err != nil {
		return "", err
	}
	return devs[serial], nil
}

// Pair pairs with an Android 11+ wireless debugging endpoint.
func (c *Client) Pair(ctx context.Context, address, code string) error {
	out, errOut, err := c.run(ctx, c.timeout, "pair", address, code)
	if err != nil {
		return err
	}
	combined := strings.ToLower(out + "\n" + errOut)
	if strings.Contains(combined, "successfully paired") {
		return nil
	}
	return fmt.Errorf("配对失败: %s", short(out+" "+errOut, 300))
}

// Connect connects to address and waits until adb reports the device state.
func (c *Client) Connect(ctx context.Context, address string) error {
	out, errOut, err := c.run(ctx, c.timeout, "connect", address)
	if err != nil {
		return err
	}
	combined := strings.ToLower(out + "\n" + errOut)
	if strings.Contains(combined, "failed to connect") || strings.Contains(combined, "unable to connect") ||
		strings.Contains(combined, "cannot connect") {
		return fmt.Errorf("连接 %s 失败: %s", address, short(out+" "+errOut, 300))
	}
	lastState := ""
	for i := 0; i < 20; i++ {
		state, err := c.State(ctx, address)
		if err != nil {
			return err
		}
		lastState = state
		switch state {
		case "device":
			return nil
		case "unauthorized":
			return fmt.Errorf("设备未授权：请在电视/盒子上确认「允许 USB 调试」弹窗后重试")
		case "offline":
			// keep waiting briefly, adb may still be waking up
		case "":
			// connect output may be delayed, keep polling
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	if lastState == "" {
		return fmt.Errorf("连接 %s 失败: %s", address, short(out+" "+errOut, 300))
	}
	return fmt.Errorf("等待设备 %s 就绪超时（当前状态：%s）", address, lastState)
}

func (c *Client) Disconnect(ctx context.Context, address string) error {
	_, _, err := c.run(ctx, c.timeout, "disconnect", address)
	return err
}

// Shell runs one command on the device and returns its stdout.
func (c *Client) Shell(ctx context.Context, serial, command string, timeout time.Duration) (string, error) {
	if timeout <= 0 {
		timeout = c.timeout
	}
	out, errOut, err := c.run(ctx, timeout, "-s", serial, "shell", command)
	if err != nil {
		return out, err
	}
	if len(errOut) > 0 && out == "" {
		return out, fmt.Errorf("adb shell 出错: %s", short(errOut, 300))
	}
	return out, nil
}

// Install runs `adb install -r` for one APK.
func (c *Client) Install(ctx context.Context, serial, apkPath string) (string, error) {
	timeout := c.installTimeout
	out, errOut, err := c.run(ctx, timeout, "-s", serial, "install", "-r", apkPath)
	combined := strings.TrimSpace(out + "\n" + errOut)
	if err == nil && strings.Contains(combined, "Success") {
		return combined, nil
	}
	if err == nil {
		err = fmt.Errorf("adb install 未返回 Success")
	}
	return combined, fmt.Errorf("安装失败: %s", short(combined, 500))
}

// Pull downloads one remote file to localPath (used to read app icons out of
// installed APKs). It uses the same generous timeout as installs.
func (c *Client) Pull(ctx context.Context, serial, remotePath, localPath string) error {
	timeout := c.installTimeout
	out, errOut, err := c.run(ctx, timeout, "-s", serial, "pull", remotePath, localPath)
	if err != nil {
		return err
	}
	st, statErr := os.Stat(localPath)
	if statErr != nil {
		return fmt.Errorf("adb pull 未生成文件: %s", short(out+" "+errOut, 300))
	}
	if st.Size() == 0 {
		return fmt.Errorf("adb pull 得到的文件为空: %s", remotePath)
	}
	return nil
}

// MDNSServices returns the raw output of `adb mdns services`, which lists
// Android 11+ wireless debugging endpoints advertised on the local network.
func (c *Client) MDNSServices(ctx context.Context) string {
	out, errOut, err := c.run(ctx, 3*time.Second, "mdns", "services")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out + "\n" + errOut)
}
