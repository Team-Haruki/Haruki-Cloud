package sekai

import (
	"context"
	"net/http"
	"testing"

	"haruki-cloud/internal/pjsk/drawsite"
)

// Every way of reading captured game data has to ask for the player's consent.
func TestEveryCapturedReadDecidesWhereToDraw(t *testing.T) {
	var (
		consent string
		status  int
	)
	client := connectionsClient(t, true, func(w http.ResponseWriter, _ *http.Request) {
		if consent != "" {
			w.Header().Set("X-Haruki-Abroad-Render", consent)
		}
		w.WriteHeader(status)
		if status == http.StatusOK {
			_, _ = w.Write([]byte(`{"upload_time":5}`))
		}
	})
	reads := map[string]struct {
		status int
		read   func(context.Context) error
	}{
		"suite": {http.StatusOK, func(ctx context.Context) error {
			_, _, err := client.GetSuiteDataBodyConditionalContext(ctx, "jp", 1, "qq", "me", 0)
			return err
		}},
		"suite fields": {http.StatusOK, func(ctx context.Context) error {
			_, _, err := client.GetSuiteDataFieldsBodyConditionalContext(ctx, "jp", 1, "qq", "me", 0, []string{"userCards"})
			return err
		}},
		"mysekai": {http.StatusOK, func(ctx context.Context) error {
			_, _, err := client.GetMySekaiDataBodyConditionalContext(ctx, "jp", 1, "qq", "me", 0)
			return err
		}},
		"unchanged": {http.StatusNotModified, func(ctx context.Context) error {
			_, _, err := client.getPrivateData(ctx, "jp", ToolboxDataTypeSuite, 1, "qq", "me", 5)
			return err
		}},
		"single value": {http.StatusOK, func(ctx context.Context) error {
			_, err := client.GetUploadTimeContext(ctx, "jp", ToolboxDataTypeSuite, 1, "qq", "me")
			return err
		}},
	}
	for name, tc := range reads {
		for _, value := range []string{"allowed", ""} {
			consent, status = value, tc.status
			ctx := drawsite.WithRequest(t.Context(), "qq", drawsite.Overseas)
			if err := tc.read(ctx); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if got, want := drawsite.IsOverseas(ctx), value == "allowed"; got != want {
				t.Errorf("%s with consent %q: overseas = %v, want %v", name, value, got, want)
			}
		}
	}
}
