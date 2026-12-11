// SPDX-License-Identifier: Apache-2.0

// Package openai implements engine.Provider against the OpenAI Chat Completions
// wire format via the official github.com/openai/openai-go/v3 SDK. The same
// implementation drives any OpenAI-compatible endpoint — notably OpenRouter
// (github.com/openai/openai-go/v3 pointed at https://openrouter.ai/api/v1) and a
// local llama-server — because they share the wire format and differ only in base
// URL. Construct an OpenRouter provider with NewOpenRouter or New(..., WithBaseURL).
//
// This provider carries the load-bearing half of Spoon's provider-neutral
// tool-call model (IMPLEMENTATION_PLAN §1): OpenAI delivers tool calls as a
// tool_calls array whose arguments are a JSON *string* that is fragmented across
// streaming deltas. The streaming path reassembles those fragments by tool-call
// index (via the SDK's ChatCompletionAccumulator) before exposing a single,
// complete engine.ToolCall.Input. Reassembling that string is the entire reason
// this provider exists alongside the Anthropic one, whose format is structurally
// different (pre-parsed input on tool_use blocks).
//
// Fail-loud (IMPLEMENTATION_PLAN §0.8): every SDK/transport error is returned
// wrapped; the provider never retries, falls back, or switches models. Recovery
// is the loop's and router's job, not the provider's.
package openai

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	oai "github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
	"github.com/openai/openai-go/v3/shared"

	"github.com/hordruma/spoon/internal/engine"
)

// DefaultBaseURL is OpenAI's production API endpoint. Callers pin it explicitly
// (see WithBaseURL) so that a stray OPENAI_BASE_URL in the process environment —
// for example one imported from an untrusted workspace .env — cannot silently
// redirect API traffic and the credentials that ride with it.
const DefaultBaseURL = "https://api.openai.com/v1"

// openRouterBaseURL is the OpenRouter OpenAI-compatible endpoint. Pointing the
// OpenAI SDK here yields a working OpenRouter provider (IMPLEMENTATION_PLAN §1).
const openRouterBaseURL = "https://openrouter.ai/api/v1"

// deepSeekBaseURL is DeepSeek's OpenAI-compatible endpoint.
const deepSeekBaseURL = "https://api.deepseek.com/v1"

const (
	ollamaBaseURL      = "http://localhost:11434/v1"
	llamaServerBaseURL = "http://localhost:8080/v1"
)

// Provider is an engine.Provider backed by the OpenAI Chat Completions API (or any
// OpenAI-compatible endpoint). It is safe for concurrent use: oai.Client and its
// per-request calls are stateless with respect to the Provider.
type Provider struct {
	client oai.Client
	name   string
}

// compile-time assurance that Provider satisfies the frozen interface.
var _ engine.Provider = (*Provider)(nil)

// config accumulates optional construction settings before the SDK client is
// built. It is not exposed; callers mutate it through Option values.
type config struct {
	baseURL    string
	httpClient *http.Client
	name       string
}

// Option customises a Provider at construction time.
type Option func(*config)

// WithBaseURL overrides the API base URL. Use it to target an OpenAI-compatible
// backend such as OpenRouter ("https://openrouter.ai/api/v1") or a local
// llama-server. NewOpenRouter is the convenience wrapper for the OpenRouter case.
func WithBaseURL(baseURL string) Option {
	return func(c *config) { c.baseURL = baseURL }
}

// WithHTTPClient injects a custom *http.Client. Primarily a test seam (point it at
// an httptest.Server), but also usable for proxies and custom transports.
func WithHTTPClient(hc *http.Client) Option {
	return func(c *config) { c.httpClient = hc }
}

// WithName overrides the string returned by Name(). Defaults to "openai", or
// "openrouter" when built via NewOpenRouter.
func WithName(name string) Option {
	return func(c *config) { c.name = name }
}

// New constructs an OpenAI provider. The API key is passed straight to the SDK;
// this package never reads environment variables (key management is the caller's
// concern, via the keychain seam in IMPLEMENTATION_PLAN §3.2).
func New(apiKey string, opts ...Option) *Provider {
	cfg := &config{name: "openai"}
	for _, o := range opts {
		o(cfg)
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

	return &Provider{
		client: oai.NewClient(reqOpts...),
		name:   cfg.name,
	}
}

// NewOpenRouter constructs a provider pointed at OpenRouter's OpenAI-compatible
// endpoint. It is exactly New with the OpenRouter base URL and name defaulted in;
// trailing opts still win, so a caller may override the base URL or inject an HTTP
// client for tests.
func NewOpenRouter(apiKey string, opts ...Option) *Provider {
	base := []Option{WithBaseURL(openRouterBaseURL), WithName("openrouter")}
	return New(apiKey, append(base, opts...)...)
}

// NewDeepSeek constructs a provider pointed at DeepSeek's OpenAI-compatible
// endpoint. It is exactly New with the DeepSeek base URL and name defaulted in;
// trailing opts still win, so a caller may override the base URL or inject an HTTP
// client for tests.
func NewDeepSeek(apiKey string, opts ...Option) *Provider {
	base := []Option{WithBaseURL(deepSeekBaseURL), WithName("deepseek")}
	return New(apiKey, append(base, opts...)...)
}

// NewOllama constructs a provider for Ollama's OpenAI-compatible local API.
// Ollama does not require a real API key, but the SDK requires a non-empty
// credential field, so a local sentinel is supplied and never sent elsewhere.
func NewOllama(opts ...Option) *Provider {
	base := []Option{WithBaseURL(ollamaBaseURL), WithName("ollama")}
	return New("ollama-local", append(base, opts...)...)
}

// NewLlamaServer constructs a provider for llama.cpp's llama-server defaults.
func NewLlamaServer(opts ...Option) *Provider {
	base := []Option{WithBaseURL(llamaServerBaseURL), WithName("llama-server")}
	return New("llama-server-local", append(base, opts...)...)
}

// Name identifies the provider for routing, logging, and events. It reflects the
// configured backend: "openai" by default, "openrouter" via NewOpenRouter, or any
// value set with WithName.
func (p *Provider) Name() string { return p.name }

// Generate performs a single non-streaming completion. Any SDK/transport error is
// returned wrapped (fail-loud); the provider never retries or falls back.
func (p *Provider) Generate(ctx context.Context, req engine.Request) (*engine.Response, error) {
	params, err := p.buildParams(req)
	if err != nil {
		return nil, err
	}

	completion, err := p.client.Chat.Completions.New(ctx, params)
	if err != nil {
		return nil, fmt.Errorf("openai: generate: %w", err)
	}

	return toResponse(*completion)
}

// Stream performs a streaming completion. Text arrives as StreamChunk.TextDelta;
// fragmented tool-call arguments are reassembled by index across deltas (via the
// SDK accumulator). When the stream completes cleanly a final StreamChunk with
// Done=true carries the fully assembled Response, after which the channel closes.
//
// A setup failure (bad request, connection refused, non-2xx status) is returned as
// (nil, err) — the SDK surfaces it synchronously on the stream before any chunk.
//
// A mid-stream failure is handled fail-loud within the constraint that the frozen
// StreamChunk has no error field: the goroutine emits NO Done chunk (it never
// fabricates a completed turn) and simply closes the channel. A consumer that sees
// the channel close without a Done=true terminal chunk must treat the stream as
// failed. (The lost error text is an interface limitation of StreamChunk, flagged
// for the engine owner rather than papered over here.)
func (p *Provider) Stream(ctx context.Context, req engine.Request) (<-chan engine.StreamChunk, error) {
	params, err := p.buildParams(req)
	if err != nil {
		return nil, err
	}

	stream := p.client.Chat.Completions.NewStreaming(ctx, params)
	// NewStreaming issues the request synchronously and parks any setup error on
	// the stream, so this catches connection/HTTP-status failures before we hand
	// back a channel.
	if err := stream.Err(); err != nil {
		_ = stream.Close()
		return nil, fmt.Errorf("openai: stream setup: %w", err)
	}

	out := make(chan engine.StreamChunk)
	go func() {
		defer close(out)
		defer stream.Close()

		acc := oai.ChatCompletionAccumulator{}
		for stream.Next() {
			chunk := stream.Current()
			// AddChunk concatenates content and tool-call argument fragments by
			// index into acc.ChatCompletion; that accumulation is the reassembly.
			acc.AddChunk(chunk)

			if len(chunk.Choices) > 0 {
				if delta := chunk.Choices[0].Delta.Content; delta != "" {
					select {
					case out <- engine.StreamChunk{TextDelta: delta}:
					case <-ctx.Done():
						return
					}
				}
			}
		}

		if err := stream.Err(); err != nil {
			// Fail-loud: do not emit a terminal Done chunk on error. See the
			// method doc for why the error text cannot be carried here.
			return
		}

		resp, err := toResponse(acc.ChatCompletion)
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

// buildParams translates a provider-neutral engine.Request into the SDK's
// ChatCompletionNewParams. It is shared by Generate and Stream so both speak the
// identical wire request.
func (p *Provider) buildParams(req engine.Request) (oai.ChatCompletionNewParams, error) {
	messages, err := toMessageParams(req)
	if err != nil {
		return oai.ChatCompletionNewParams{}, err
	}

	params := oai.ChatCompletionNewParams{
		Model:    shared.ChatModel(req.Model),
		Messages: messages,
	}

	if req.MaxTokens > 0 {
		// max_tokens is deprecated and rejected by current GPT/o-series models.
		// max_completion_tokens is the provider's forward-compatible output cap.
		params.MaxCompletionTokens = oai.Int(int64(req.MaxTokens))
	}
	if req.Temperature != nil {
		params.Temperature = oai.Float(*req.Temperature)
	}

	if len(req.Tools) > 0 {
		tools, err := toToolParams(req.Tools)
		if err != nil {
			return oai.ChatCompletionNewParams{}, err
		}
		params.Tools = tools
	}

	return params, nil
}

// toMessageParams maps req.System + req.Messages into the SDK message union slice.
// The neutral roles map as: System -> system message; User -> user message;
// Assistant (text and/or ToolCalls) -> assistant message with tool_calls whose
// arguments are the raw JSON string form of ToolCall.Input; Tool (ToolResults) ->
// one role:"tool" message per result, keyed by tool_call_id = CallID.
func toMessageParams(req engine.Request) ([]oai.ChatCompletionMessageParamUnion, error) {
	var msgs []oai.ChatCompletionMessageParamUnion

	if req.System != "" {
		msgs = append(msgs, oai.SystemMessage(req.System))
	}

	// The wire format requires every role:"tool" message to directly follow the
	// assistant message carrying its tool_calls. A Gate-2 adapter injection is a
	// user message the loop appends between the two, so user messages seen while
	// tool calls are still unanswered are deferred until after the results.
	outstanding := 0
	var deferred []oai.ChatCompletionMessageParamUnion
	flushDeferred := func() {
		msgs = append(msgs, deferred...)
		deferred = nil
	}

	for _, m := range req.Messages {
		switch m.Role {
		case engine.RoleSystem:
			msgs = append(msgs, oai.SystemMessage(m.Text))

		case engine.RoleUser:
			if outstanding > 0 {
				deferred = append(deferred, oai.UserMessage(m.Text))
			} else {
				msgs = append(msgs, oai.UserMessage(m.Text))
			}

		case engine.RoleAssistant:
			am := oai.ChatCompletionAssistantMessageParam{}
			// Always send a string content, even when empty: an assistant turn
			// with no text and no tool calls (e.g. a truncated reasoning-only
			// reply being re-sent for continuation) would otherwise serialize as
			// content:null, which Ollama rejects with "invalid message content
			// type: <nil>". OpenAI accepts "" alongside tool_calls too.
			if m.Text != "" || len(m.ToolCalls) == 0 {
				am.Content.OfString = oai.String(m.Text)
			}
			for _, tc := range m.ToolCalls {
				// Arguments cross the wire as a JSON string; ToolCall.Input is
				// already that reassembled raw JSON, so pass it through verbatim.
				args := string(tc.Input)
				if args == "" {
					args = "{}"
				}
				am.ToolCalls = append(am.ToolCalls, oai.ChatCompletionMessageToolCallUnionParam{
					OfFunction: &oai.ChatCompletionMessageFunctionToolCallParam{
						ID: tc.ID,
						Function: oai.ChatCompletionMessageFunctionToolCallFunctionParam{
							Name:      tc.Name,
							Arguments: args,
						},
					},
				})
			}
			msgs = append(msgs, oai.ChatCompletionMessageParamUnion{OfAssistant: &am})
			outstanding = len(m.ToolCalls)

		case engine.RoleTool:
			for _, tr := range m.ToolResults {
				msgs = append(msgs, oai.ToolMessage(tr.Content, tr.CallID))
				outstanding--
			}
			if outstanding <= 0 {
				outstanding = 0
				flushDeferred()
			}

		default:
			return nil, fmt.Errorf("openai: unsupported message role %q", m.Role)
		}
	}
	flushDeferred()

	return msgs, nil
}

// toToolParams projects engine.ToolSpecs into OpenAI function tools. Each ToolSpec
// schema (JSON Schema) becomes the function's parameters object.
func toToolParams(specs []engine.ToolSpec) ([]oai.ChatCompletionToolUnionParam, error) {
	tools := make([]oai.ChatCompletionToolUnionParam, 0, len(specs))
	for _, spec := range specs {
		fn := shared.FunctionDefinitionParam{Name: spec.Name}
		if spec.Description != "" {
			fn.Description = oai.String(spec.Description)
		}
		if len(spec.Schema) > 0 {
			var schema shared.FunctionParameters
			if err := json.Unmarshal(spec.Schema, &schema); err != nil {
				return nil, fmt.Errorf("openai: tool %q has invalid JSON schema: %w", spec.Name, err)
			}
			fn.Parameters = schema
		}
		tools = append(tools, oai.ChatCompletionFunctionTool(fn))
	}
	return tools, nil
}

// toResponse normalises a (possibly stream-accumulated) ChatCompletion into the
// neutral engine.Response: assistant text + tool_calls with arguments as raw JSON,
// token usage, model, and a mapped stop reason. It is the single conversion path
// for both Generate and Stream, so the two agree by construction.
func toResponse(cc oai.ChatCompletion) (*engine.Response, error) {
	if len(cc.Choices) == 0 {
		return nil, fmt.Errorf("openai: response contained no choices")
	}
	choice := cc.Choices[0]

	msg := engine.Message{
		Role: engine.RoleAssistant,
		Text: choice.Message.Content,
	}

	for _, tc := range choice.Message.ToolCalls {
		// Only function tool calls carry the arguments-as-JSON-string shape this
		// provider normalises; ignore custom-tool variants (never emitted for the
		// function tools we send).
		if tc.Type != "" && tc.Type != "function" {
			continue
		}
		args := tc.Function.Arguments
		if args == "" {
			// A tool call with no arguments is faithfully the empty JSON object.
			args = "{}"
		}
		msg.ToolCalls = append(msg.ToolCalls, engine.ToolCall{
			ID:    tc.ID,
			Name:  tc.Function.Name,
			Input: json.RawMessage(args),
		})
	}

	return &engine.Response{
		Message: msg,
		Usage: engine.Usage{
			InputTokens:  int(cc.Usage.PromptTokens),
			OutputTokens: int(cc.Usage.CompletionTokens),
		},
		Model:         cc.Model,
		StopReason:    mapStopReason(choice.FinishReason),
		RawStopReason: choice.FinishReason,
	}, nil
}

// mapStopReason folds OpenAI finish_reason values into the neutral StopReason set.
// "function_call" is the deprecated single-function form and maps like tool_calls.
func mapStopReason(finishReason string) engine.StopReason {
	switch finishReason {
	case "tool_calls", "function_call":
		return engine.StopToolUse
	case "stop":
		return engine.StopEndTurn
	case "length":
		return engine.StopMaxTokens
	case "content_filter":
		return engine.StopRefusal
	default:
		return engine.StopOther
	}
}

// accumulateChunks feeds ordered stream chunks through the SDK accumulator and
// normalises the fully reassembled completion. Stream uses the same accumulator +
// toResponse pair; this helper isolates that reassembly path so it can be driven
// directly (with fragmented tool-call arguments) in tests, without a live stream.
func accumulateChunks(chunks []oai.ChatCompletionChunk) (*engine.Response, error) {
	acc := oai.ChatCompletionAccumulator{}
	for i, c := range chunks {
		if !acc.AddChunk(c) {
			return nil, fmt.Errorf("openai: chunk %d could not be accumulated (stream id mismatch)", i)
		}
	}
	return toResponse(acc.ChatCompletion)
}
