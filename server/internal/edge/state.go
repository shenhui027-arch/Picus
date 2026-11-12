package edge

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const credentialFile = "credential.json"

// ErrNoCredential means the state directory holds no credential yet: the Edge is not enrolled.
var ErrNoCredential = errors.New("edge: not enrolled")

// Credential is what an Edge keeps after enrolling. It is the Edge's long-lived secret.
type Credential struct {
	Server     string `json:"server"`
	DeviceID   int64  `json:"device_id"`
	Credential string `json:"credential"`
	// Insecure records that the administrator accepted a plain http:// server at enroll time, so
	// the later argument-less "run" under systemd accepts it too.
	Insecure bool `json:"insecure,omitempty"`
}

// LoadCredential reads the stored credential, or returns ErrNoCredential.
func LoadCredential(stateDir string) (Credential, error) {
	path := filepath.Join(stateDir, credentialFile)
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Credential{}, ErrNoCredential
	}
	if err != nil {
		return Credential{}, fmt.Errorf("读取凭据文件失败：%w", err)
	}
	var c Credential
	if err := json.Unmarshal(raw, &c); err != nil {
		return Credential{}, fmt.Errorf("凭据文件已损坏（%s）：%w", path, err)
	}
	if c.Server == "" || c.Credential == "" {
		return Credential{}, fmt.Errorf("凭据文件内容不完整：%s", path)
	}
	return c, nil
}

// SaveCredential writes the credential atomically with mode 0600 inside a 0700 directory.
func SaveCredential(stateDir string, c Credential) error {
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return fmt.Errorf("创建状态目录失败：%w", err)
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(stateDir, ".credential-*")
	if err != nil {
		return fmt.Errorf("写入凭据失败：%w", err)
	}
	defer os.Remove(tmp.Name()) // no-op after a successful rename
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		return fmt.Errorf("写入凭据失败：%w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("写入凭据失败：%w", err)
	}
	if err := os.Rename(tmp.Name(), filepath.Join(stateDir, credentialFile)); err != nil {
		return fmt.Errorf("写入凭据失败：%w", err)
	}
	return nil
}
