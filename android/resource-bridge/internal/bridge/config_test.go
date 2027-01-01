package bridge

import (
	"encoding/json"
	"strings"
	"testing"
)

func validConfig() Config {
	return Config{SocketName: "@seraph.resources.fixture", AllowedUID: 10123, SourceFilesRoot: "/storage/emulated/0/Android/data/com.heavenburnsred/files", MaxClients: 8, RequestTimeoutMS: 3000}
}

func TestConfigRejectsAmbiguousOrUnsafeValues(t *testing.T) {
	cfg := validConfig()
	data, _ := json.Marshal(cfg)
	if _, err := DecodeConfig(data); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*Config){
		func(c *Config) { c.AllowedUID = -1 },
		func(c *Config) { c.AllowedUID = 0 },
		func(c *Config) { c.AllowedUID = 1 << 32 },
		func(c *Config) { c.SocketName = "/data/local/tmp/sock" },
		func(c *Config) { c.SocketName = "@bad/path" },
		func(c *Config) { c.SocketName = "@" },
		func(c *Config) { c.SourceFilesRoot = "relative/files" },
		func(c *Config) { c.SourceFilesRoot = "/root/../files" },
		func(c *Config) { c.SourceFilesRoot = "/root\\files" },
		func(c *Config) { c.MaxClients = 0 },
		func(c *Config) { c.MaxClients = 65 },
		func(c *Config) { c.RequestTimeoutMS = 0 },
		func(c *Config) { c.RequestTimeoutMS = 30001 },
	} {
		copy := cfg
		change(&copy)
		if err := copy.Validate(); err == nil {
			t.Errorf("accepted unsafe config %+v", copy)
		}
	}
	for _, invalid := range []string{
		string(data) + " {}",
		strings.Replace(string(data), "\"allowed_uid\":10123", "\"allowed_uid\":10123,\"allow_all_uids\":true", 1),
		strings.Repeat(" ", MaxConfigLen+1),
		"null",
	} {
		if _, err := DecodeConfig([]byte(invalid)); err == nil {
			t.Error("accepted malformed or unknown configuration")
		}
	}
}
