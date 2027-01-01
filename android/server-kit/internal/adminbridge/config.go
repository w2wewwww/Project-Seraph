package adminbridge

import (
	"bytes"
	"errors"
	"io"
	"net"
	"os"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// GameSettings reads only the fields needed by the local bridge. Other game
// settings remain owned by Lilypad, and no secrets are returned to the browser.
type GameSettings struct {
	Listen string `yaml:"listen"`
	TLS    struct {
		Enabled bool `yaml:"enabled"`
	} `yaml:"tls"`
	DB struct {
		DSN string `yaml:"dsn"`
	} `yaml:"db"`
	DataDir   string `yaml:"data_dir"`
	Constants struct {
		AdminToken string `yaml:"adminToken"`
	} `yaml:"constants"`
}

func LoadSettings(path string) (GameSettings, error) {
	var settings GameSettings
	f, err := os.Open(path)
	if err != nil {
		return settings, errors.New("cannot open isolated game configuration")
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 1<<20+1))
	if err != nil || len(b) > 1<<20 {
		return settings, errors.New("invalid game configuration size")
	}
	dec := yaml.NewDecoder(bytes.NewReader(b))
	if err := dec.Decode(&settings); err != nil {
		return settings, errors.New("invalid game configuration YAML")
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return settings, errors.New("expected one game configuration document")
	}
	if len(settings.Constants.AdminToken) < 16 || strings.ContainsAny(settings.Constants.AdminToken, "\r\n") {
		return settings, errors.New("isolated configuration needs an admin token of at least 16 characters")
	}
	if settings.DB.DSN == "" || settings.DataDir == "" {
		return settings, errors.New("isolated configuration requires PostgreSQL and master data")
	}
	if err := ValidateLoopbackListen(settings.Listen); err != nil {
		return settings, err
	}
	return settings, nil
}

func ValidateLoopbackListen(address string) error {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return errors.New("listen address must be an explicit loopback IP and port")
	}
	ip := net.ParseIP(host)
	n, err := strconv.Atoi(port)
	if ip == nil || !ip.IsLoopback() || err != nil || n < 1024 || n > 65535 {
		return errors.New("listen address must be an explicit loopback IP and unprivileged port")
	}
	return nil
}

func (settings GameSettings) BaseURL() string {
	scheme := "http"
	if settings.TLS.Enabled {
		scheme = "https"
	}
	return scheme + "://" + settings.Listen
}
