package common

import (
	"context"
	"errors"
	"testing"

	"haruki-cloud/internal/observability/commandtrace"
	"haruki-cloud/internal/pjsk/drawing"
)

func TestRenderImageRejectsMissingClientBeforeBuilding(t *testing.T) {
	built := false
	build := func(string) (int, error) {
		built = true
		return 0, nil
	}
	draw := func(int) (drawing.ImageResult, error) {
		t.Fatal("draw called without a drawing client")
		return drawing.ImageResult{}, nil
	}
	_, err := RenderImage(context.Background(), nil, build, "query", draw)
	if !errors.Is(err, drawing.ErrNotConfigured) || built {
		t.Fatalf("err = %v, built = %v", err, built)
	}
}

func TestRenderImageBuildsUnderTraceAndDraws(t *testing.T) {
	client := drawing.NewHarukiDrawingClient("http://drawing.invalid")
	t.Cleanup(func() { _ = client.Close() })
	ctx, trace := commandtrace.WithTrace(context.Background())

	wantErr := errors.New("build failed")
	_, err := RenderImage(ctx, client, func(string) (int, error) { return 0, wantErr }, "bad", func(int) (drawing.ImageResult, error) {
		t.Fatal("draw called after a build error")
		return drawing.ImageResult{}, nil
	})
	if !errors.Is(err, wantErr) {
		t.Fatalf("build error = %v", err)
	}

	var drawn int
	image, err := RenderImage(ctx, client, func(query string) (int, error) { return len(query), nil }, "four", func(payload int) (drawing.ImageResult, error) {
		drawn = payload
		return drawing.ImageBytes([]byte("png")), nil
	})
	if err != nil || drawn != 4 {
		t.Fatalf("drawn = %d, err = %v", drawn, err)
	}
	if data, err := image.Bytes(ctx); err != nil || string(data) != "png" {
		t.Fatalf("image = %q, %v", data, err)
	}
	var builds int
	for _, operation := range trace.Snapshot().Operations {
		if operation.Name == PayloadBuildStage {
			builds = operation.Count
		}
	}
	if builds != 2 {
		t.Fatalf("%s count = %d, want 2", PayloadBuildStage, builds)
	}
}
