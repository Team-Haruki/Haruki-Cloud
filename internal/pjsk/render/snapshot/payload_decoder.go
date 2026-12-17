package snapshot

import (
	"fmt"
	"sync"

	"github.com/klauspost/compress/zstd"
)

const (
	// payloadDecoderConcurrency bounds concurrent cache-body decodes; each
	// slot keeps its own block buffers.
	payloadDecoderConcurrency = 4
	// payloadDecoderMaxWindow matches the largest window the Toolbox client
	// accepts, so any body it decoded once decodes again here.
	payloadDecoderMaxWindow = 512 << 20
	// payloadDecodeSlack keeps DecodeAll on its fast path, which wants a
	// little spare capacity past the content size.
	payloadDecodeSlack = 64
)

// payloadDecoder decodes compressed private-data cache bodies. The decoder is
// built on first use, so a cache that only ever holds decoded bodies never
// allocates one.
type payloadDecoder struct {
	once    sync.Once
	decoder *zstd.Decoder
	err     error
}

// decode returns the size-byte JSON a cached zstd body decodes to. The body
// decoded to exactly size bytes when it was stored, which bounds the output.
func (d *payloadDecoder) decode(body []byte, size int) ([]byte, error) {
	d.once.Do(func() {
		d.decoder, d.err = zstd.NewReader(nil,
			zstd.WithDecoderConcurrency(payloadDecoderConcurrency),
			zstd.WithDecoderMaxWindow(payloadDecoderMaxWindow),
			zstd.WithDecoderLowmem(true),
			// DecodeAll may only fill the presized destination.
			zstd.WithDecodeAllCapLimit(true),
		)
	})
	if d.err != nil {
		return nil, fmt.Errorf("snapshot: payload decoder init failed: %w", d.err)
	}
	out, err := d.decoder.DecodeAll(body, make([]byte, 0, size+payloadDecodeSlack))
	if err != nil {
		return nil, fmt.Errorf("snapshot: cached payload decode failed: %w", err)
	}
	if len(out) != size {
		return nil, fmt.Errorf("snapshot: cached payload decoded to %d bytes, want %d", len(out), size)
	}
	return out, nil
}
