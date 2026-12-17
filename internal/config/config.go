package config

import (
	"os"
	"path/filepath"
)

type Config struct {
	Home       string
	DataDir    string
	Addr       string
	SocketPath string
	FileRoots  string
}

func Load(home, dataDir, addr string) *Config {
	if home == "" {
		home = os.Getenv("CPANEL_HOME")
	}
	if home == "" {
		home = "/opt/cpanel"
	}
	if dataDir == "" {
		dataDir = os.Getenv("CPANEL_DATA")
	}
	if dataDir == "" {
		dataDir = filepath.Join(home, "data")
	}
	if addr == "" {
		addr = os.Getenv("CPANEL_ADDR")
	}
	if addr == "" {
		addr = "127.0.0.1:9999"
	}
	sock := os.Getenv("CPANEL_SOCKET")
	if sock == "" {
		sock = filepath.Join(dataDir, "agent.sock")
	}
	roots := os.Getenv("CPANEL_FILE_ROOTS")
	if roots == "" {
		roots = "/"
	}
	return &Config{
		Home:       home,
		DataDir:    dataDir,
		Addr:       addr,
		SocketPath: sock,
		FileRoots:  roots,
	}
}

func (c *Config) EnsureDirs() error {
	for _, dir := range []string{c.DataDir, filepath.Join(c.DataDir, "backups"), filepath.Join(c.DataDir, "logs", "tasks"), filepath.Join(c.DataDir, "nginx", "sites")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
	}
	return nil
}
