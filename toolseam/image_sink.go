package toolseam

import (
	"context"
	"sync"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
)

// ImageSink collects the images a tool call returned (Result.Images) so the
// chat loop can put them on the call's tool message, where the provider
// converters send them to the model.
type ImageSink struct {
	mu     sync.Mutex
	images []*llmv1.ImagePart
}

// Add appends images to the sink.
func (s *ImageSink) Add(images []*llmv1.ImagePart) {
	if s == nil || len(images) == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.images = append(s.images, images...)
}

// Images returns what was collected.
func (s *ImageSink) Images() []*llmv1.ImagePart {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]*llmv1.ImagePart(nil), s.images...)
}

type imageSinkKey struct{}

// WithImageSink returns ctx carrying s.
func WithImageSink(ctx context.Context, s *ImageSink) context.Context {
	return context.WithValue(ctx, imageSinkKey{}, s)
}

// ImageSinkFrom returns the sink in ctx, or nil.
func ImageSinkFrom(ctx context.Context) *ImageSink {
	s, _ := ctx.Value(imageSinkKey{}).(*ImageSink)
	return s
}
