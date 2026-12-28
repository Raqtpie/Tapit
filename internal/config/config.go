// Package config loads only Tapit's own configuration.
package config

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"tapit/internal/storage"
	"tapit/internal/transport"
	"tapit/internal/transport/relay"
)

type Config struct {
	Storage storage.Config `yaml:"storage"`
	Daemon  struct {
		Relay  string `yaml:"relay"`
		Listen string `yaml:"listen"`
	} `yaml:"daemon"`
}

const example = `storage:
  driver: sqlite
  sqlite:
    path: tapit.db
daemon:
  listen: 127.0.0.1:7789
  relay: 127.0.0.1:7788
`

func Home(flag string) (string, error) {
	if flag == "" {
		flag = os.Getenv("TAPIT_HOME")
	}
	if flag == "" {
		root, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		flag = filepath.Join(root, ".tapit")
	}
	return filepath.Abs(flag)
}

func Path(home string) string { return filepath.Join(home, "config.yaml") }

// Init never replaces a pre-existing file, even if it is invalid.
func Init(home string) (Config, error) { return InitWithRelay(home, "") }

// InitWithRelay seeds a new profile without rewriting an existing YAML file.
func InitWithRelay(home, addr string) (Config, error) {
	contents := example
	if addr != "" {
		if _, err := relay.Endpoint(addr); err != nil {
			return Config{}, err
		}
		contents = strings.Replace(example, "relay: 127.0.0.1:7788", "relay: "+strconv.Quote(addr), 1)
	}
	if err := os.MkdirAll(home, 0700); err != nil {
		return Config{}, err
	}
	f, err := os.OpenFile(Path(home), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err == nil {
		_, werr := io.WriteString(f, contents)
		if err := errors.Join(werr, f.Close()); err != nil {
			return Config{}, err
		}
	} else if !errors.Is(err, os.ErrExist) {
		return Config{}, err
	}
	c, err := Load(home)
	if err == nil && addr != "" && c.Daemon.Relay != addr {
		return Config{}, errors.New("existing configuration kept; set daemon.relay in config.yaml or pass --relay to pair")
	}
	return c, err
}

func Load(home string) (Config, error) {
	var c Config
	p := Path(home)
	info, err := os.Lstat(p)
	if errors.Is(err, os.ErrNotExist) {
		return c, errors.New("Tapit is not initialized. Run tapit init")
	}
	if err != nil {
		return c, err
	}
	if !info.Mode().IsRegular() || info.Size() > 64<<10 {
		return c, errors.New("expected a regular config.yaml up to 64 KiB")
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return c, err
	}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	c.Daemon.Listen = "127.0.0.1:7789"
	c.Daemon.Relay = "127.0.0.1:7788"
	// Never include YAML source or a future DSN in diagnostics.
	if decoder.Decode(&c) != nil || decoder.Decode(new(any)) != io.EOF {
		return Config{}, errors.New("invalid Tapit config.yaml (check fields and YAML syntax)")
	}
	if err = transport.CheckLoopback(c.Daemon.Listen); err != nil {
		return Config{}, err
	}
	if _, err = relay.Endpoint(c.Daemon.Relay); err != nil {
		return Config{}, err
	}
	if c.Storage.Driver == "sqlite" {
		v := c.Storage.SQLite.Path
		if strings.TrimSpace(v) == "" || v == ":memory:" {
			return Config{}, errors.New("storage.sqlite.path must be a file path")
		}
		if strings.HasPrefix(v, "~/") {
			root, err := os.UserHomeDir()
			if err != nil {
				return Config{}, err
			}
			v = filepath.Join(root, v[2:])
		} else if !filepath.IsAbs(v) {
			v = filepath.Join(home, v)
		}
		c.Storage.SQLite.Path = filepath.Clean(v)
		if c.Storage.SQLite.Path == p {
			return Config{}, errors.New("storage path overlaps config.yaml")
		}
	}
	return c, nil
}
