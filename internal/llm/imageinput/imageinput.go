// Package imageinput decides whether a provider/model accepts image input.
//
// It is the one place that answers the question. The answer is Yes, No or
// Unknown: the provider kind gives the default, and a stored per-model override
// (set by a person, or learned when a model rejected an image) wins over it.
package imageinput

import (
	"strings"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/internal/llm/providerkind"
	"google.golang.org/protobuf/proto"
)

// Support is whether a model accepts image input.
type Support int

const (
	// Unknown: offer image tools and learn from the result.
	Unknown Support = iota
	Yes
	No
)

func (s Support) String() string {
	switch s {
	case Yes:
		return "yes"
	case No:
		return "no"
	default:
		return "unknown"
	}
}

// ForKind is the provider kind's default.
//
// Ollama's converter never sends images (it substitutes a text note), and the
// CLI providers take text only, so those are No. OpenAI, OpenRouter and Bedrock
// front many models, some text-only, so they are Unknown.
func ForKind(k providerkind.Kind) Support {
	switch k {
	case providerkind.Anthropic, providerkind.Gemini:
		return Yes
	case providerkind.Ollama, providerkind.CursorCLI, providerkind.ClaudeCodeV2:
		return No
	default:
		return Unknown
	}
}

// Source is where an answer came from.
type Source int

const (
	SourceProviderDefault Source = iota
	SourceLearned
	SourceUser
)

// CanSendImages reports whether llmd can send images to this kind at all.
// For a kind that cannot, no override changes the answer.
func CanSendImages(k providerkind.Kind) bool {
	return ForKind(k) != No
}

// Override is a stored per-model value: Unknown means none.
type Override struct {
	Support Support
	Source  Source // SourceLearned or SourceUser
}

// Resolve answers for one model of a provider of kind k: a stored override
// wins over the kind's default, except for a kind that cannot send images.
func Resolve(k providerkind.Kind, o Override) (Support, Source) {
	if !CanSendImages(k) || o.Support == Unknown {
		return ForKind(k), SourceProviderDefault
	}
	return o.Support, o.Source
}

// Placeholder is the text that stands in for an image a model cannot take.
const Placeholder = "[image omitted: provider has no image input]"

// HasImages reports whether any message carries an image.
func HasImages(msgs []*llmv1.Message) bool {
	for _, m := range msgs {
		if len(m.GetImages()) > 0 {
			return true
		}
	}
	return false
}

// SendingImageNow reports whether the last message is a user message with an
// image: the user is sending an image this turn.
func SendingImageNow(msgs []*llmv1.Message) bool {
	if len(msgs) == 0 {
		return false
	}
	last := msgs[len(msgs)-1]
	return last.GetRole() == "user" && len(last.GetImages()) > 0
}

// StripImages returns msgs with every image replaced by a Placeholder line in
// the message's text. Messages without images are shared, not copied; msgs
// is not modified.
func StripImages(msgs []*llmv1.Message) []*llmv1.Message {
	out := make([]*llmv1.Message, len(msgs))
	for i, m := range msgs {
		if len(m.GetImages()) == 0 {
			out[i] = m
			continue
		}
		c, _ := proto.Clone(m).(*llmv1.Message)
		note := strings.TrimSpace(strings.Repeat(Placeholder+"\n", len(c.GetImages())))
		c.Images = nil
		c.Content = strings.TrimSpace(strings.TrimSpace(c.GetContent()) + "\n" + note)
		out[i] = c
	}
	return out
}

// imageErrorHints are phrases providers use when a model rejects image input.
var imageErrorHints = []string{
	"image input",
	"image_url",
	"does not support image",
	"doesn't support image",
	"not support images",
	"vision",
	"multimodal",
	"multi-modal",
	"image content",
	"images are not supported",
	"image is not supported",
}

// IsImageRejection reports whether a provider error looks like the model
// refusing image input. It is a heuristic over the error text; callers use it
// only for a round that actually sent images.
func IsImageRejection(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, h := range imageErrorHints {
		if strings.Contains(msg, h) {
			return true
		}
	}
	return false
}
