package config

import (
	"os"
	"strings"
	"testing"
)

func TestValidatedConfig(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, k := range strings.Fields("DATA_DIR CACHE_DIR BIND_ADDR SERVICE_ACCOUNT_FILE APP_TITLE TS_HOSTNAME APP_PASSWORD PUBLIC_URL PORT SERVER_PORT TS_DISABLE TS_FUNNEL") {
		t.Setenv(k, "")
	}
	t.Setenv("DATA_DIR", "   ")
	if err := os.WriteFile(".env", []byte("LONG_LINE="+strings.Repeat("a", 100000)+"\nAFTER_LINE=ok"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Unsetenv("LONG_LINE"); os.Unsetenv("AFTER_LINE") })
	c, err := LoadValidated()
	if err != nil || c.DataDir != "data" || c.AppTitle != "CloudReader" || c.BindAddr == "" || c.TSHostname == "" || c.CacheDir == "" || c.ServiceAccountFile == "" || c.AppPassword != "" || c.PublicURL != "" || os.Getenv("AFTER_LINE") != "ok" {
		t.Fatal(c, err)
	}
	for _, pair := range strings.Fields("PORT=0 PORT=65536 PORT=no MAX_CACHE_MB=-1 MEM_LIMIT_MB=-2 AUTO_CHECK_HOURS=-1 AUTO_BACKUP_HOURS=-3 TS_DISABLE=oops TS_FUNNEL=2") {
		t.Run(pair, func(t *testing.T) {
			k, v, _ := strings.Cut(pair, "=")
			t.Setenv(k, v)
			if _, err := LoadValidated(); err == nil {
				t.Fatal(pair)
			}
		})
	}
	if err := os.WriteFile(".env", []byte(strings.Repeat("a", 4<<20)), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadValidated(); err == nil {
		t.Fatal("oversized line")
	}
}
