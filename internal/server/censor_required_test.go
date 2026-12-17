package server

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"

	harukiConfig "haruki-cloud/config"
	pjskenttest "haruki-cloud/database/pjsk/enttest"
	sekaienttest "haruki-cloud/database/sekai/enttest"
	usersenttest "haruki-cloud/database/users/enttest"
	"haruki-cloud/internal/storage"
)

func TestImageModerationConfiguredNeedsBothTencentCredentials(t *testing.T) {
	preserveServerConfig(t)
	cases := []struct {
		id, key string
		want    bool
	}{
		{"", "", false},
		{"id", "", false},
		{"", "key", false},
		{"  ", "key", false},
		{"id", "key", true},
	}
	for _, tc := range cases {
		harukiConfig.Cfg = harukiConfig.Config{}
		harukiConfig.Cfg.Censor.TencentSecretID = tc.id
		harukiConfig.Cfg.Censor.TencentSecretKey = tc.key
		if got := imageModerationConfigured(); got != tc.want {
			t.Fatalf("imageModerationConfigured(id=%q, key=%q) = %v, want %v", tc.id, tc.key, got, tc.want)
		}
	}
}

// With Tencent IMS credentials and no usable censor DB there is no censor
// service, and startup says that profile background uploads will be refused.
func TestInitCensorWithCredentialsAndUnusableDBReportsFailClosed(t *testing.T) {
	const dsn = "postgres://censor:secret@db.invalid/censor"
	for _, tc := range []struct {
		name, dbType, dbURL, wantMsg string
	}{
		{"missing DB config", "", "", "censor_db_type/censor_db_url are not set"},
		{"failing DB driver", "missing-driver", dsn, "failed to connect to Censor DB"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			preserveServerConfig(t)
			harukiConfig.Cfg = harukiConfig.Config{}
			harukiConfig.Cfg.Censor.TencentSecretID = "id"
			harukiConfig.Cfg.Censor.TencentSecretKey = "key"
			harukiConfig.Cfg.Censor.CensorDBType = tc.dbType
			harukiConfig.Cfg.Censor.CensorDBURL = tc.dbURL
			var output bytes.Buffer
			if got := initCensorIfEnabled(t.Context(), startupTestLogger(&output)); got != nil {
				t.Fatal("an unusable censor DB must not yield a censor service")
			}
			logged := output.String()
			if !strings.Contains(logged, tc.wantMsg) || !strings.Contains(logged, "profile background uploads will be refused") {
				t.Fatalf("startup log does not report the fail-closed state: %s", logged)
			}
			if strings.Contains(logged, "secret") {
				t.Fatalf("startup log leaks the censor DSN: %s", logged)
			}
		})
	}
}

// Without credentials an unusable censor DB keeps the old behaviour: no
// moderation and no fail-closed warning.
func TestInitCensorWithoutCredentialsStaysDisabled(t *testing.T) {
	preserveServerConfig(t)
	harukiConfig.Cfg = harukiConfig.Config{}
	harukiConfig.Cfg.Censor.CensorDBType = "missing-driver"
	harukiConfig.Cfg.Censor.CensorDBURL = "dsn"
	var output bytes.Buffer
	if got := initCensorIfEnabled(t.Context(), startupTestLogger(&output)); got != nil {
		t.Fatal("invalid censor driver should fail without a service")
	}
	if strings.Contains(output.String(), "will be refused") {
		t.Fatalf("no credentials, so moderation is off, not fail-closed: %s", output.String())
	}
}

func TestSekaiRuntimeBindingsInheritImageModerationRequirement(t *testing.T) {
	preserveServerConfig(t)
	harukiConfig.Cfg = harukiConfig.Config{}
	suffix := time.Now().UnixNano()
	sekaiClient := sekaienttest.Open(t, "sqlite3", fmt.Sprintf("file:server_censor_req_sekai_%d?mode=memory&cache=shared&_fk=1", suffix))
	defer func() { _ = sekaiClient.Close() }()
	pjskClient := pjskenttest.Open(t, "sqlite3", fmt.Sprintf("file:server_censor_req_pjsk_%d?mode=memory&cache=shared&_fk=1", suffix))
	defer func() { _ = pjskClient.Close() }()
	usersClient := usersenttest.Open(t, "sqlite3", fmt.Sprintf("file:server_censor_req_users_%d?mode=memory&cache=shared&_fk=1", suffix))
	defer func() { _ = usersClient.Close() }()

	for _, required := range []bool{false, true} {
		services := newSekaiRuntimeServices(sekaiClient, pjskClient, renderRuntimeServices{
			users:                   usersClient,
			imageModerationRequired: required,
		}, nil, nil, storage.Set{})
		if services.bindings == nil {
			t.Fatal("bindings need the users database")
		}
		if got := services.bindings.ImageModerationRequired(); got != required {
			t.Fatalf("bindings ImageModerationRequired() = %v, want %v", got, required)
		}
	}
}
