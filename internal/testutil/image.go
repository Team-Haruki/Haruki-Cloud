package testutil

import "context"

// ImageBytes resolves a rendered image result to its bytes so tests can
// assert on the payload of an `...Image` render entry point. It accepts the
// (result, error) pair of the call directly: ImageBytes(c.RenderXImage(q)).
func ImageBytes[T interface {
	Bytes(context.Context) ([]byte, error)
}](image T, err error) ([]byte, error) {
	if err != nil {
		return nil, err
	}
	return image.Bytes(context.Background())
}
