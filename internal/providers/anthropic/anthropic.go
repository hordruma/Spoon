// SPDX-License-Identifier: Apache-2.0

// Package anthropic implements engine.Provider using Anthropic's Messages API.
// It normalises Anthropic text and tool_use content blocks into Spoon's
// provider-neutral conversation model.
package anthropic

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	antsdk "github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/option"

	"github.com/hordruma/spoon/internal/engine"
)

// DefaultBaseURL is Anthropic's production Messages API endpoint. Callers pin it
// explicitly (see WithBaseURL) so that a stray ANTHROPIC_BASE_URL in the process
// environment — for example one imported from an untrusted workspace .env —
// cannot silently redirect API traffic and the credentials that ride with it.
const DefaultBaseURL = "https://api.anthropic.com"

type Provider struct {
	client antsdk.Client
}

var _ engine.Provider = (*Provider)(nil)

type config struct {
	baseURL    string
	httpClient *http.Client
}

type Option func(*config)

func WithBaseURL(baseURL string) Option {
	return func(c *config) { c.baseURL = baseURL }
}

func WithHTTPClient(client *http.Client) Option {
	return func(c *config) { c.httpClient = client }
}

// New creates an Anthropic provider. Key discovery and storage remain the
// caller's responsibility so this package never reads process environment.
func New(apiKey string, opts ...Option) *Provider {
	cfg := &config{}
	for _, opt := range opts {
		opt(cfg)
	}
	// WithMaxRetries(0) honours the engine.Provider fail-loud contract: the
	// router owns recovery, so the SDK must never silently retry (and thus never
	// re-bill tokens or mask rate-limit pressure) behind the loop's back.
	reqOpts := []option.RequestOption{option.WithAPIKey(apiKey), option.WithMaxRetries(0)}
	if cfg.baseURL != "" {
		reqOpts = append(reqOpts, option.WithBaseURL(cfg.baseURL))
	}
	if cfg.httpClient != nil {
		reqOpts = append(reqOpts, option.WithHTTPClient(cfg.httpClient))
	}
	return &Provider{client: antsdk.NewClient(reqOpts...)}
}

func (p *Provider) Name() string { return "anthropic" }

func (p *Provider) Generate(ctx context.Context, req engine.Request) (*engine.Response, error) {
	params, err := buildParams(req)
	if err != nil {
		return nil, err
	}
	msg, err := p.client.Messages.New(ctx, params)
	if err != nil {
		return nil, fmt.Errorf("anthropic: generate: %w", err)
	}
	return toResponse(*msg)
}

// Stream emits text deltas and a final, fully accumulated response. As with the
// frozen StreamChunk contract used by the OpenAI provider, a mid-stream error is
// represented by channel closure without a Done chunk.
func (p *Provider) Stream(ctx context.Context, req engine.Request) (<-chan engine.StreamChunk, error) {
	params, err := buildParams(req)
	if err != nil {
		return nil, err
	}
	stream := p.client.Messages.NewStreaming(ctx, params)
	if err := stream.Err(); err != nil {
		_ = stream.Close()
		return nil, fmt.Errorf("anthropic: stream setup: %w", err)
	}

	out := make(chan engine.StreamChunk)
	go func() {
		defer close(out)
		defer stream.Close()
		var accumulated antsdk.Message
		for stream.Next() {
			event := stream.Current()
			if err := accumulated.Accumulate(event); err != nil {
				return
			}
			if event.Type == "content_block_delta" && event.Delta.Type == "text_delta" && event.Delta.Text != "" {
				select {
				case out <- engine.StreamChunk{TextDelta: event.Delta.Text}:
				case <-ctx.Done():
					return
				}
			}
		}
		if stream.Err() != nil {
			return
		}
		resp, err := toResponse(accumulated)
		if err != nil {
			return
		}
		select {
		case out <- engine.StreamChunk{Done: true, Response: resp}:
		case <-ctx.Done():
		}
	}()
	return out, nil
}

func buildParams(req engine.Request) (antsdk.MessageNewParams, error) {
	messages, system, err := toMessageParams(req)
	if err != nil {
		return antsdk.MessageNewParams{}, err
	}
	params := antsdk.MessageNewParams{
		Model:     antsdk.Model(req.Model),
		MaxTokens: int64(req.MaxTokens),
		Messages:  messages,
		System:    system,
	}
	if params.MaxTokens <= 0 {
		params.MaxTokens = 16384
	}
	// Prompt caching: ephemeral breakpoints on the last system block and on the
	// final message's last content block let each loop step reuse the previous
	// step's prefix instead of re-paying the whole transcript.
	if len(system) > 0 {
		system[len(system)-1].CacheControl = antsdk.NewCacheControlEphemeralParam()
	}
	if len(messages) > 0 {
		content := messages[len(messages)-1].Content
		if len(content) > 0 {
			if cc := content[len(content)-1].GetCacheControl(); cc != nil {
				*cc = antsdk.NewCacheControlEphemeralParam()
			}
		}
	}
	if req.Temperature != nil {
		params.Temperature = antsdk.Float(*req.Temperature)
	}
	for _, spec := range req.Tools {
		var schema antsdk.ToolInputSchemaParam
		if err := json.Unmarshal(spec.Schema, &schema); err != nil {
			return antsdk.MessageNewParams{}, fmt.Errorf("anthropic: tool %q has invalid JSON schema: %w", spec.Name, err)
		}
		tool := antsdk.ToolUnionParamOfTool(schema, spec.Name)
		if spec.Description != "" {
			tool.OfTool.Description = antsdk.String(spec.Description)
		}
		params.Tools = append(params.Tools, tool)
	}
	return params, nil
}

func toMessageParams(req engine.Request) ([]antsdk.MessageParam, []antsdk.TextBlockParam, error) {
	var messages []antsdk.MessageParam
	var system []antsdk.TextBlockParam
	if req.System != "" {
		system = append(system, antsdk.TextBlockParam{Text: req.System})
	}
	// The Messages API requires strictly alternating user/assistant roles, and
	// both RoleTool and RoleUser map to user messages (the loop appends adapter
	// injections adjacent to tool results). A run of consecutive tool/user
	// messages is merged into one user message: tool_result blocks first, in
	// order, then text blocks.
	var pendingResults, pendingTexts []antsdk.ContentBlockParamUnion
	flushUser := func() {
		if len(pendingResults)+len(pendingTexts) == 0 {
			return
		}
		messages = append(messages, antsdk.NewUserMessage(append(pendingResults, pendingTexts...)...))
		pendingResults, pendingTexts = nil, nil
	}
	for _, m := range req.Messages {
		switch m.Role {
		case engine.RoleSystem:
			if m.Text != "" {
				system = append(system, antsdk.TextBlockParam{Text: m.Text})
			}
		case engine.RoleUser:
			pendingTexts = append(pendingTexts, antsdk.NewTextBlock(m.Text))
		case engine.RoleAssistant:
			flushUser()
			blocks := make([]antsdk.ContentBlockParamUnion, 0, 1+len(m.ToolCalls))
			if m.Text != "" {
				blocks = append(blocks, antsdk.NewTextBlock(m.Text))
			}
			for _, call := range m.ToolCalls {
				var input any = map[string]any{}
				if len(call.Input) > 0 {
					if err := json.Unmarshal(call.Input, &input); err != nil {
						return nil, nil, fmt.Errorf("anthropic: tool call %q has invalid JSON input: %w", call.ID, err)
					}
				}
				blocks = append(blocks, antsdk.NewToolUseBlock(call.ID, input, call.Name))
			}
			messages = append(messages, antsdk.NewAssistantMessage(blocks...))
		case engine.RoleTool:
			for _, result := range m.ToolResults {
				pendingResults = append(pendingResults, antsdk.NewToolResultBlock(result.CallID, result.Content, result.IsError))
			}
		default:
			return nil, nil, fmt.Errorf("anthropic: unsupported message role %q", m.Role)
		}
	}
	flushUser()
	return messages, system, nil
}

func toResponse(msg antsdk.Message) (*engine.Response, error) {
	neutral := engine.Message{Role: engine.RoleAssistant}
	for _, block := range msg.Content {
		switch block.Type {
		case "text":
			neutral.Text += block.Text
		case "tool_use":
			input := block.Input
			if len(input) == 0 {
				input = json.RawMessage(`{}`)
			}
			if !json.Valid(input) {
				return nil, fmt.Errorf("anthropic: tool %q returned invalid JSON input", block.Name)
			}
			neutral.ToolCalls = append(neutral.ToolCalls, engine.ToolCall{ID: block.ID, Name: block.Name, Input: input})
		}
	}
	return &engine.Response{
		Message: neutral,
		Usage:   engine.Usage{InputTokens: int(msg.Usage.InputTokens), OutputTokens: int(msg.Usage.OutputTokens)},
		Model:   string(msg.Model), StopReason: mapStopReason(string(msg.StopReason)),
		RawStopReason: string(msg.StopReason),
	}, nil
}

func mapStopReason(reason string) engine.StopReason {
	switch reason {
	case "end_turn", "stop_sequence":
		return engine.StopEndTurn
	case "tool_use":
		return engine.StopToolUse
	case "max_tokens":
		return engine.StopMaxTokens
	case "refusal":
		return engine.StopRefusal
	case "model_context_window_exceeded":
		return engine.StopContextExceeded
	case "pause_turn":
		return engine.StopPauseTurn
	default:
		return engine.StopOther
	}
}
