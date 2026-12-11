// internal/config/config.go
package config

import (
	"fmt"
	"os"

	"github.com/BurntSushi/toml"
)

type Config struct {
	Host string `toml:"host"`
	Key  string `toml:"key"`
	Name string `toml:"name"`
	Port int    `toml:"port"`
	// Listen makes mwb wait for the Windows peer to connect, for peers such
	// as a locked-down Windows PC that refuses incoming connections. Host is
	// the only peer accepted.
	Listen bool `toml:"listen"`
	// Clipboard shares copied text with the peer in both directions and
	// accepts small images from it. Defaults to true.
	Clipboard *bool `toml:"clipboard"`
}

func Load(path string) (*Config, error) {
	var cfg Config
	if _, err := toml.DecodeFile(path, &cfg); err != nil {
		return nil, fmt.Errorf("decode config: %w", err)
	}
	if cfg.Host == "" {
		return nil, fmt.Errorf("config: host is required")
	}
	if cfg.Key == "" {
		return nil, fmt.Errorf("config: key is required")
	}
	if cfg.Port == 0 {
		cfg.Port = 15100
	}
	if cfg.Name == "" {
		hostname, _ := os.Hostname()
		if hostname == "" {
			hostname = "linux"
		}
		cfg.Name = hostname
	}
	if len(cfg.Name) > 15 {
		cfg.Name = cfg.Name[:15]
	}
	return &cfg, nil
}

func (c *Config) MessagePort() int {
	return c.Port + 1
}

// ShareClipboard reports whether clipboard sharing is enabled.
func (c *Config) ShareClipboard() bool {
	return c.Clipboard == nil || *c.Clipboard
}
