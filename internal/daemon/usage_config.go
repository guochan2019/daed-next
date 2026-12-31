package daemon

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"daed-next/internal/compiler"
)

const UsageAddress = "127.0.0.1:19527"

func usageConfig(mode, token string) string {
	return fmt.Sprintf("# Managed by DaeStudio\napi {\n    enabled: true\n    listen: '%s'\n    secret: '%s'\n    config_write: false\n    direct_stats: %t\n}\n", UsageAddress, token, mode == "full")
}

// The browser only sees the fixed include name. Keep the token in a private
// file next to the real entry config, outside the downloadable config text
// and state snapshots. Never replace a pre-existing file or follow a symlink.
func (m *Manager) UsageToken(mode string, create bool) (string, error) {
	name := compiler.UsageInclude(mode)
	if name == "" {
		return "", errors.New("未知出口统计模式")
	}
	target, err := m.configTarget()
	if err != nil {
		return "", err
	}
	path := filepath.Join(filepath.Dir(target), name)
	info, err := os.Lstat(path)
	if os.IsNotExist(err) && create {
		var buf [32]byte
		rand.Read(buf[:])
		token := hex.EncodeToString(buf[:])
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return "", err
		}
		_, err = f.WriteString(usageConfig(mode, token))
		if err == nil {
			err = f.Sync()
		}
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			os.Remove(path)
			return "", err
		}
		return token, nil
	}
	if err != nil {
		return "", err
	}
	invalid := errors.New("统计配置文件格式或权限异常，已保留原文件")
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 1024 {
		return "", invalid
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	_, tail, _ := strings.Cut(string(data), "secret: '")
	token, _, _ := strings.Cut(tail, "'")
	if _, err := hex.DecodeString(token); err != nil || len(token) != 64 || string(data) != usageConfig(mode, token) {
		return "", invalid
	}
	return token, nil
}
