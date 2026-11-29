package config

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/hyperme-sh/hypermesh-cli/internal/api"
)

type operatorSession struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
}

func (c Config) operatorPath() string {
	digest := sha256.Sum256([]byte(strings.TrimRight(c.APIBase, "/") + "\x00" + c.TenantID))
	return filepath.Join(c.Dir, "operator-sessions", hex.EncodeToString(digest[:])+".json")
}

func (c Config) WriteOperatorSession(token string, expiresAt time.Time) error {
	path := c.operatorPath()
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return errors.New("could not create the operator session directory")
	}
	if !privateOperatorPath(dir, true) {
		return errors.New("the operator session directory must be private")
	}
	data, err := json.Marshal(operatorSession{Token: token, ExpiresAt: expiresAt})
	if err != nil {
		return errors.New("could not encode the operator session")
	}
	protected, err := protectOperatorSession(data)
	if err != nil {
		return errors.New("could not protect the operator session")
	}
	file, err := os.CreateTemp(dir, ".session-*")
	if err != nil {
		return errors.New("could not create the operator session file")
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(protected)
	closeErr := file.Close()
	if writeErr != nil || closeErr != nil || os.Rename(file.Name(), path) != nil {
		return errors.New("could not store the operator session")
	}
	return nil
}

func (c Config) OperatorSession() (string, error) {
	path := c.operatorPath()
	if !privateOperatorPath(filepath.Dir(path), true) || !privateOperatorPath(path, false) {
		return "", errors.New("operator session required. Run hypermesh login --operator")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", errors.New("could not read the operator session")
	}
	data, err := unprotectOperatorSession(raw)
	if err != nil {
		return "", errors.New("could not open the operator session. Run hypermesh login --operator")
	}
	var session operatorSession
	if json.Unmarshal(data, &session) != nil || session.Token == "" {
		return "", errors.New("operator session is invalid. Run hypermesh login --operator")
	}
	remaining := time.Until(session.ExpiresAt)
	if remaining <= 0 || remaining > api.MaxOperatorSessionAge {
		return "", errors.New("operator session expired. Run hypermesh login --operator")
	}
	return session.Token, nil
}

func privateOperatorPath(path string, directory bool) bool {
	info, err := os.Lstat(path)
	if err != nil || !operatorSessionModeAllowed(info.Mode()) {
		return false
	}
	if directory {
		return info.IsDir()
	}
	return info.Mode().IsRegular() && info.Size() <= 64<<10
}
