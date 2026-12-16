package app

import (
	"fmt"
	"testing"
	"time"

	sekaienttest "haruki-cloud/database/sekai/enttest"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/provider"

	_ "github.com/mattn/go-sqlite3"
)

// MySekai reads its database tables through each region's provider row
// store; regions whose provider has no database are left to the registry
// and local fallback.
func TestMySekaiDatabasesUseTheProviderRowStores(t *testing.T) {
	dsn := fmt.Sprintf("file:app_mysekai_rows_%d?mode=memory&cache=shared&_fk=1", time.Now().UnixNano())
	client := sekaienttest.Open(t, "sqlite3", dsn)
	t.Cleanup(func() { _ = client.Close() })
	withDB := provider.NewDatabaseProvider(client, renderregion.JP, provider.WithSekaiDatabase("sqlite3", dsn))
	t.Cleanup(func() { _ = withDB.Close() })
	withoutDB := provider.NewDatabaseProvider(client, renderregion.EN)

	databases := mysekaiDatabases(map[renderregion.Value]provider.MasterDataProvider{
		renderregion.JP: withDB,
		renderregion.EN: withoutDB,
		renderregion.TW: nil,
	})
	if len(databases) != 1 || databases[renderregion.JP] == nil {
		t.Fatalf("databases = %#v, want only JP", databases)
	}
	if any(databases[renderregion.JP]) != any(withDB.MySekai()) {
		t.Fatal("MySekai must read through the provider's own row store, not a second connection")
	}
}
