package bridge

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
	"time"
)

const MaxConfigLen = 16 * 1024

type Config struct {
	SocketName       string `json:"socket_name"`
	AllowedUID       int64  `json:"allowed_uid"`
	SourceFilesRoot  string `json:"source_files_root"`
	MaxClients       int    `json:"max_clients"`
	RequestTimeoutMS int    `json:"request_timeout_ms"`
}

func LoadConfig(configPath string) (Config, error) {
	f, err := os.Open(configPath)
	if err != nil {
		return Config{}, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, MaxConfigLen+1))
	if err != nil {
		return Config{}, err
	}
	return DecodeConfig(data)
}

func DecodeConfig(data []byte) (Config, error) {
	var cfg Config
	if len(data) == 0 || len(data) > MaxConfigLen {
		return cfg, errors.New("config size is outside bounds")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return cfg, fmt.Errorf("decode config: %w", err)
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return Config{}, errors.New("config must contain one JSON object")
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func (cfg Config) Validate() error {
	if !ValidSocketName(cfg.SocketName) {
		return errors.New("socket_name must be an abstract @name using ASCII letters, digits, dot, underscore or hyphen")
	}
	// UID 0 and wildcards are not client identities. Deployment uses the exact
	// UID assigned to the new offline package; a dedicated shell UID can be used
	// for a documented fixture probe before the APK is ready.
	if cfg.AllowedUID <= 0 || cfg.AllowedUID > 0xffffffff {
		return errors.New("allowed_uid must be one explicit positive Linux UID")
	}
	if cfg.SourceFilesRoot == "" || !strings.HasPrefix(cfg.SourceFilesRoot, "/") || path.Clean(cfg.SourceFilesRoot) != cfg.SourceFilesRoot || strings.ContainsAny(cfg.SourceFilesRoot, "\\\x00\r\n") {
		return errors.New("source_files_root must be a clean absolute Android/Linux path")
	}
	if cfg.MaxClients < 1 || cfg.MaxClients > 64 {
		return errors.New("max_clients must be between 1 and 64")
	}
	if cfg.RequestTimeoutMS < 1 || cfg.RequestTimeoutMS > 30000 {
		return errors.New("request_timeout_ms must be between 1 and 30000")
	}
	return nil
}

func (cfg Config) Timeout() time.Duration {
	return time.Duration(cfg.RequestTimeoutMS) * time.Millisecond
}

func ValidSocketName(name string) bool {
	if len(name) < 2 || len(name) > 80 || name[0] != '@' {
		return false
	}
	for i := 1; i < len(name); i++ {
		b := name[i]
		if b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '.' || b == '_' || b == '-' {
			continue
		}
		return false
	}
	return true
}
