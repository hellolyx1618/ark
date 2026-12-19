package llm

import (
	"context"
	"iter"
	"strings"

	adkmodel "google.golang.org/adk/v2/model"
	"google.golang.org/genai"
)

// streamTextModel repairs how adk-utils-go's completions model assembles the
// final response of a stream.
//
// The model yields each SSE text delta as a partial response, then a final
// response whose text is strings.Join(deltas, "\n") (v1.5.0,
// genai/openai/completions/openai.go). Those deltas are pieces of one text, so
// the extra newlines split every token or phrase onto its own line. Live views
// hide the problem because they draw the partial responses; ADK persists only
// the final one, so reopening the conversation, and every later prompt built
// from its history, show the broken text.
//
// This wrapper keeps the partial responses untouched and rebuilds the final
// response's answer text by concatenating those deltas. Reasoning parts, tool
// calls, usage and the rest of the final response pass through unchanged.
type streamTextModel struct {
	adkmodel.LLM
}

var (
	_ adkmodel.LLM                  = (*streamTextModel)(nil)
	_ adkmodel.RunHTTPOptionsFilter = (*streamTextModel)(nil)
	_ adkmodel.RunLabelsFilter      = (*streamTextModel)(nil)
)

// GenerateContent implements adkmodel.LLM.
func (m *streamTextModel) GenerateContent(ctx context.Context, req *adkmodel.LLMRequest, stream bool) iter.Seq2[*adkmodel.LLMResponse, error] {
	if !stream {
		return m.LLM.GenerateContent(ctx, req, stream)
	}
	return func(yield func(*adkmodel.LLMResponse, error) bool) {
		var text strings.Builder
		hasText := false
		for resp, err := range m.LLM.GenerateContent(ctx, req, true) {
			if err != nil || resp == nil {
				if !yield(resp, err) {
					return
				}
				continue
			}
			if resp.Partial {
				if appendStreamedText(&text, resp) {
					hasText = true
				}
				if !yield(resp, nil) {
					return
				}
				continue
			}
			if hasText {
				resp = withStreamedText(resp, text.String())
				text.Reset()
				hasText = false
			}
			if !yield(resp, nil) {
				return
			}
		}
	}
}

// RunHTTPOptions forwards ADK's optional HTTP option filtering.
func (m *streamTextModel) RunHTTPOptions(opts *genai.HTTPOptions) *genai.HTTPOptions {
	if f, ok := m.LLM.(adkmodel.RunHTTPOptionsFilter); ok {
		return f.RunHTTPOptions(opts)
	}
	return opts
}

// RunLabels forwards ADK's optional run-label filtering.
func (m *streamTextModel) RunLabels(labels map[string]string) map[string]string {
	if f, ok := m.LLM.(adkmodel.RunLabelsFilter); ok {
		return f.RunLabels(labels)
	}
	return labels
}

// appendStreamedText adds a partial response's answer text to dst. Thought
// parts are reasoning, not answer text, so they are left alone.
func appendStreamedText(dst *strings.Builder, resp *adkmodel.LLMResponse) bool {
	if resp.Content == nil {
		return false
	}
	written := false
	for _, part := range resp.Content.Parts {
		if part == nil || part.Thought || part.Text == "" {
			continue
		}
		dst.WriteString(part.Text)
		written = true
	}
	return written
}

// withStreamedText returns a copy of the final response with its answer text
// set to the concatenation of the streamed deltas. The response is copied so
// an underlying model's retained value is not mutated; its other parts keep
// their original order and content.
func withStreamedText(resp *adkmodel.LLMResponse, text string) *adkmodel.LLMResponse {
	if resp == nil || resp.Content == nil {
		return resp
	}
	parts := make([]*genai.Part, 0, len(resp.Content.Parts)+1)
	replaced := false
	for _, part := range resp.Content.Parts {
		if part == nil {
			parts = append(parts, nil)
			continue
		}
		if !part.Thought && part.Text != "" {
			if replaced {
				continue
			}
			clone := *part
			clone.Text = text
			parts = append(parts, &clone)
			replaced = true
			continue
		}
		parts = append(parts, part)
	}
	if !replaced {
		// The upstream final response normally carries the joined text part.
		// If it does not, keep the streamed answer rather than dropping it,
		// placing it before tool calls so the content part order stays valid.
		at := len(parts)
		for i, part := range parts {
			if part != nil && (part.FunctionCall != nil || part.FunctionResponse != nil) {
				at = i
				break
			}
		}
		parts = append(parts, nil)
		copy(parts[at+1:], parts[at:])
		parts[at] = &genai.Part{Text: text}
	}
	content := *resp.Content
	content.Parts = parts
	out := *resp
	out.Content = &content
	return &out
}
