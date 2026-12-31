package config

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type Config struct {
	Port               int
	BindAddr           string
	ServiceAccountFile string
	ServiceAccountJSON string
	GDriveFolderID     string
	GDriveUploadURL    string
	GDriveUploadSecret string
	LocalLibraryDir    string
	DataDir            string
	CacheDir           string
	MaxCacheMB         int64
	MemLimitMB         int64
	AppPassword        string
	AppTitle           string
	PublicURL          string
	TSAuthKey          string
	TSHostname         string
	TSFunnel           bool
	TSDisable          bool
	AutoCheckHours     int
	AutoBackupHours    int
	PCWorkerSecret     string
	AppVersion         string
}

func Load() *Config {
	cfg, _ := loadConfig()
	return cfg
}

func LoadValidated() (*Config, error) {
	c, err := loadConfig()
	if err != nil {
		return nil, err
	}
	for _, k := range []string{"PORT", "SERVER_PORT", "MAX_CACHE_MB", "MEM_LIMIT_MB", "AUTO_CHECK_HOURS", "AUTO_BACKUP_HOURS"} {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			if _, err := strconv.Atoi(v); err != nil {
				return nil, fmt.Errorf("%s: %w", k, err)
			}
		}
	}
	for _, k := range []string{"TS_FUNNEL", "TS_DISABLE"} {
		if _, ok := parseBool(os.Getenv(k)); !ok && strings.TrimSpace(os.Getenv(k)) != "" {
			return nil, fmt.Errorf("%s: invalid boolean", k)
		}
	}
	if err := c.Validate(); err != nil {
		return nil, err
	}
	return c, nil
}

func (c *Config) Validate() error {
	if c.Port < 1 || c.Port > 65535 {
		return fmt.Errorf("PORT must be 1-65535")
	}
	for k, v := range map[string]int64{"MAX_CACHE_MB": c.MaxCacheMB, "MEM_LIMIT_MB": c.MemLimitMB, "AUTO_CHECK_HOURS": int64(c.AutoCheckHours), "AUTO_BACKUP_HOURS": int64(c.AutoBackupHours)} {
		if v < 0 {
			return fmt.Errorf("%s must be non-negative", k)
		}
	}
	return nil
}

func loadConfig() (*Config, error) {
	err := loadDotEnv(".env")

	dataDir := envStr("DATA_DIR", "data")
	cfg := &Config{
		Port:               envInt("PORT", envInt("SERVER_PORT", 3042)),
		BindAddr:           envStr("BIND_ADDR", "0.0.0.0"),
		ServiceAccountFile: envStr("SERVICE_ACCOUNT_FILE", "service-account.json"),
		ServiceAccountJSON: envStr("SERVICE_ACCOUNT_JSON", ""),
		GDriveFolderID:     strings.TrimSpace(envStr("GDRIVE_FOLDER_ID", "")),
		GDriveUploadURL:    strings.TrimSpace(envStr("GDRIVE_UPLOAD_URL", "")),
		GDriveUploadSecret: strings.TrimSpace(envStr("GDRIVE_UPLOAD_SECRET", "")),
		LocalLibraryDir:    strings.TrimSpace(envStr("LOCAL_LIBRARY_DIR", "")),
		DataDir:            dataDir,
		CacheDir:           envStr("CACHE_DIR", filepath.Join(dataDir, "cache")),
		MaxCacheMB:         int64(envInt("MAX_CACHE_MB", 512)),
		MemLimitMB:         int64(envInt("MEM_LIMIT_MB", 160)),
		AppPassword:        envStr("APP_PASSWORD", ""),
		AppTitle:           envStr("APP_TITLE", "CloudReader"),
		PublicURL:          strings.TrimRight(strings.TrimSpace(envStr("PUBLIC_URL", "")), "/"),
		TSAuthKey:          strings.TrimSpace(envStr("TS_AUTHKEY", "")),
		TSHostname:         strings.TrimSpace(envStr("TS_HOSTNAME", "cloudreader")),
		TSFunnel:           envBool("TS_FUNNEL", false),
		TSDisable:          envBool("TS_DISABLE", false),
		AutoCheckHours:     envInt("AUTO_CHECK_HOURS", 6),
		AutoBackupHours:    envInt("AUTO_BACKUP_HOURS", 24),
		PCWorkerSecret:     strings.TrimSpace(envStr("PC_WORKER_SECRET", "")),
		AppVersion:         "2.0.0",
	}

	// Auto-detect a Google Service Account JSON file in the current directory if default doesn't exist.
	if cfg.ServiceAccountJSON == "" {
		if _, err := os.Stat(cfg.ServiceAccountFile); err != nil {
			if found := findServiceAccountJSON("."); found != "" {
				cfg.ServiceAccountFile = found
			}
		}
	}

	if cfg.TSDisable {
		cfg.TSAuthKey = ""
		cfg.TSFunnel = false
	}

	// Allow pasting a full Google Drive folder URL into GDRIVE_FOLDER_ID.
	cfg.GDriveFolderID = extractFolderID(cfg.GDriveFolderID)

	return cfg, err
}

func extractFolderID(raw string) string {
	if raw == "" {
		return ""
	}
	if idx := strings.Index(raw, "/folders/"); idx >= 0 {
		rest := raw[idx+len("/folders/"):]
		if q := strings.IndexAny(rest, "?/#"); q >= 0 {
			rest = rest[:q]
		}
		return strings.TrimSpace(rest)
	}
	return strings.TrimSpace(raw)
}

func findServiceAccountJSON(dir string) string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".json") {
			continue
		}
		p := filepath.Join(dir, e.Name())
		b, err := os.ReadFile(p)
		if err != nil || len(b) > 100*1024 {
			continue
		}
		var probe struct {
			Type        string `json:"type"`
			ClientEmail string `json:"client_email"`
		}
		if json.Unmarshal(b, &probe) == nil && probe.Type == "service_account" && probe.ClientEmail != "" {
			return p
		}
	}
	return ""
}

func loadDotEnv(path string) error {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			continue
		}
		k := strings.TrimSpace(line[:eq])
		v := strings.TrimSpace(line[eq+1:])
		if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
			v = v[1 : len(v)-1]
		}
		if _, exists := os.LookupEnv(k); !exists {
			_ = os.Setenv(k, v)
		}
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

func envStr(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && (def == "" || strings.TrimSpace(v) != "") {
		return v
	}
	return def
}

func envInt(key string, def int) int {
	if v, ok := os.LookupEnv(key); ok && strings.TrimSpace(v) != "" {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			return n
		}
	}
	return def
}

func parseBool(v string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true, true
	case "0", "false", "no", "off":
		return false, true
	}
	return false, false
}

func envBool(key string, def bool) bool {
	if v, ok := parseBool(os.Getenv(key)); ok {
		return v
	}
	return def
}
