package handler

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	sekaienttest "haruki-cloud/database/sekai/enttest"
	"haruki-cloud/internal/pjsk/drawing"
	"haruki-cloud/internal/pjsk/parser"
	renderregion "haruki-cloud/internal/pjsk/region"
	renderapp "haruki-cloud/internal/pjsk/render/app"
	"haruki-cloud/internal/pjsk/render/assets"
	renderevent "haruki-cloud/internal/pjsk/render/event"
	rendersnapshot "haruki-cloud/internal/pjsk/render/snapshot"
	"haruki-cloud/utils/usererror"

	_ "github.com/mattn/go-sqlite3"
)

func eventRecordMasterTestApp() *renderapp.App {
	return &renderapp.App{
		Config: renderapp.Config{
			UserSnapshot: renderapp.UserSnapshotConfig{AllowFallback: true},
		},
		Events: renderevent.NewController(nil, nil, nil),
		Assets: assets.NewAssetHelper("", nil),
		Snapshots: rendersnapshot.NewStaticSnapshotProvider(&eventRecordSnapshotStub{
			detail: &drawing.DetailedProfileCardRequest{ID: "12345678901234", Region: "JP", Nickname: "Tester"},
			rawData: &rendersnapshot.RawUserData{
				UserEvents:       []rendersnapshot.RawUserEvent{{EventID: 9001, EventPoint: 100}},
				UserEventResults: []rendersnapshot.RawUserEventResult{{EventID: 9001, Rank: 10}},
			},
		}),
	}
}

func eventRecordMasterTestRequest(ctx context.Context, app *renderapp.App) *RequestContext {
	return NewRuntime(app).NewRequestContext(ctx, &CommandRequest{
		Module: parser.ModuleEvent,
		Mode:   "event-record",
		Region: "jp",
	})
}

func TestBuildEventRecordWithoutProviderReturnsMisconfigured(t *testing.T) {
	app := eventRecordMasterTestApp()
	rc := eventRecordMasterTestRequest(context.Background(), app)

	_, err := appFamilies(app).event.buildEventRecordFromSnapshot(rc, renderregion.JP)
	if err == nil {
		t.Fatal("expected an error without a master data provider")
	}
	if code := usererror.CodeOf(err); code != usererror.CodeMisconfigured {
		t.Fatalf("expected misconfigured error, got code %q (%v)", code, err)
	}
	if !strings.Contains(usererror.LogText(err), "master data provider not configured") {
		t.Fatalf("expected the provider guard to fire, got %q", usererror.LogText(err))
	}
}

func TestBuildEventRecordSurfacesMasterDataQueryFailure(t *testing.T) {
	sekaiClient := sekaienttest.Open(t, "sqlite3", fmt.Sprintf("file:handler_event_record_dberr_%d?mode=memory&cache=shared&_fk=1", time.Now().UnixNano()))
	app := eventRecordMasterTestApp()
	app.Sekai = sekaiClient
	app.Providers = sekaiTestProviders(sekaiClient)
	// A closed client makes the master data query fail instead of returning
	// an empty result.
	_ = sekaiClient.Close()
	rc := eventRecordMasterTestRequest(context.Background(), app)

	_, err := appFamilies(app).event.buildEventRecordFromSnapshot(rc, renderregion.JP)
	if err == nil {
		t.Fatal("expected the query failure to surface")
	}
	if code := usererror.CodeOf(err); code != usererror.CodeUnavailable {
		t.Fatalf("expected unavailable error, got code %q (%v)", code, err)
	}
	var typed *usererror.Error
	if !errors.As(err, &typed) || typed.Cause == nil {
		t.Fatalf("expected the DB error to be kept as the cause, got %v", err)
	}
}
