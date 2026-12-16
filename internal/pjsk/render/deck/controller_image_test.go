package deck

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"haruki-cloud/internal/pjsk/drawing"
)

func TestRenderEventPlannerImageGoesThroughControllerDrawing(t *testing.T) {
	var nilCtrl *Controller
	if _, err := nilCtrl.RenderEventPlannerImage(&drawing.EventPlannerRequest{}); err != drawing.ErrNotConfigured {
		t.Fatalf("nil controller error = %v", err)
	}
	if _, err := (&Controller{}).RenderEventPlannerImage(&drawing.EventPlannerRequest{}); err != drawing.ErrNotConfigured {
		t.Fatalf("controller without drawing error = %v", err)
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/pjsk/event/planner" {
			t.Errorf("unexpected drawing path %s", r.URL.Path)
		}
		_, _ = w.Write([]byte("planner-image"))
	}))
	defer server.Close()
	ctrl := &Controller{drawing: drawing.NewHarukiDrawingClient(server.URL, drawing.WithRetryCount(0))}
	if _, err := ctrl.RenderEventPlannerImage(nil); err == nil {
		t.Fatal("nil planner request accepted")
	}
	image, err := ctrl.WithContext(context.Background()).RenderEventPlannerImage(&drawing.EventPlannerRequest{})
	if err != nil {
		t.Fatalf("render planner: %v", err)
	}
	data, err := image.Bytes(context.Background())
	if err != nil || string(data) != "planner-image" {
		t.Fatalf("planner image = %q, %v", data, err)
	}
}
