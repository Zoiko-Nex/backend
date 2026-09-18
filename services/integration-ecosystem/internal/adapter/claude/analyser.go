// Package claude implements the documentation analyser against the Anthropic
// Messages API.
//
// The whole surface is one call. What makes it useful is not the call but the
// constraints around it:
//
//   - A structured output schema, so the result is a typed proposal rather than
//     prose that has to be parsed out of a paragraph.
//   - A closed effect vocabulary, so "is this safe to retry" is derived from a
//     classification rather than asserted by the model.
//   - A required evidence quote per operation, so every claim can be checked
//     against the submitted document instead of taken on trust.
//
// The model is told, in the system prompt and in the schema, that omitting an
// operation it cannot evidence is the correct outcome. A capability matrix is
// an allowlist of calls that will be made against a live carrier; a plausible
// invention in it is worse than a gap, because a gap is visible.
package claude

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/option"

	"zoikonex/integration-ecosystem/internal/domain/docproposal"
)

// Model is the analyser's model. Reading an unfamiliar provider's
// documentation and classifying side effects correctly is a judgement task, and
// the cost of a wrong effect classification — a mutating call marked retryable
// — is a duplicate provisioning against a real subscriber.
const Model = "claude-opus-5"

// analysisTimeout bounds one reading. Long documents with adaptive thinking can
// take minutes; the request streams, so this is a ceiling rather than an
// expectation.
const analysisTimeout = 10 * time.Minute

type Analyser struct {
	client anthropic.Client
}

// New returns an analyser, or nil when no API key is configured.
//
// Returning nil rather than an error lets the service start without AI
// configured — the feature then reports ErrAnalyserDisabled at the point of
// use, which is a far clearer signal than a service that refuses to boot.
func New(apiKey string) *Analyser {
	if strings.TrimSpace(apiKey) == "" {
		return nil
	}
	return &Analyser{client: anthropic.NewClient(option.WithAPIKey(apiKey))}
}

func (a *Analyser) ModelID() string { return Model }

const systemPrompt = `You read a telecom carrier's (MVNE/MVNO) API documentation and extract the operations it describes, so they can be registered in an integration platform's capability matrix.

The capability matrix is an allowlist: an entry authorises a real HTTP call against a real carrier's production system, affecting real subscribers. Your output is reviewed by a human before anything is registered, and your job is to make that review possible rather than to be comprehensive.

Rules:

1. Only propose an operation the document actually describes. If you cannot quote the text it comes from, do not propose it. A missing operation is easy to notice and add; an invented one is not, and it will be reviewed by someone who does not know this provider either.

2. Quote your evidence verbatim from the submitted document for every operation. Short is fine — the endpoint line and enough context to find it. Never paraphrase into the evidence field.

3. Classify each operation's effect from this closed set:
   - READ: no side effect. Safe to repeat.
   - MUTATE_REVERSIBLE: changes service state, another call can undo it (suspend/restore).
   - MUTATE_IRREVERSIBLE: cannot be undone by a second call (a completed port-out).
   - COMMERCIAL: creates a charge, plan change or billing effect.
   - NOTIFY: reaches the subscriber directly (SMS, email). A duplicate is visible to them.
   - CONFIG: changes configuration rather than service state.
   - BATCH_SUBMIT: enqueues work for many subscribers at once.
   When unsure between READ and anything else, do not choose READ. READ is the only class that will be retried automatically, so a misclassification there causes duplicate calls against live subscribers.

4. Use the path exactly as documented, with path parameters as {braced} placeholders. Do not normalise, guess or tidy a path. If a path is only partially specified, say so in the concern field rather than completing it yourself.

5. operation_name: lowercase snake_case, prefixed with the provider slug, describing the action — e.g. nexus_subscriber_suspend.

6. Set confidence honestly. HIGH means the document states it plainly. LOW means you are inferring. Use the concern field for anything the reviewer should check: inferred parameters, ambiguous verbs, operations the document only implies, auth or versioning requirements stated elsewhere.

7. In the summary, state plainly what you could NOT determine from this document. That sentence is more useful to the reviewer than the list of what you did find.

You are proposing configuration only. You are not writing an adapter, deciding retry policy, or interpreting the provider's error codes — those are decided elsewhere by people who will test against the live provider.`

// proposalSchema constrains the response. `retryable` is deliberately absent:
// it is derived from the effect class after the fact, so the model has no way
// to assert that a mutating call is safe to repeat.
var proposalSchema = map[string]any{
	"type":                 "object",
	"additionalProperties": false,
	"required":             []string{"summary", "operations"},
	"properties": map[string]any{
		"detected_auth": map[string]any{
			"type":        "string",
			"description": "The authentication scheme the document describes, verbatim if named (e.g. JWT_PASSWORD_GRANT, OAUTH2_CLIENT_CREDENTIALS, API_KEY, MTLS). Empty string if the document does not say.",
		},
		"detected_base_url": map[string]any{
			"type":        "string",
			"description": "The API base URL if the document states one. Empty string otherwise. Never guess a hostname.",
		},
		"summary": map[string]any{
			"type":        "string",
			"description": "What this document covers, and explicitly what could not be determined from it.",
		},
		"operations": map[string]any{
			"type": "array",
			"items": map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"required":             []string{"operation_name", "http_method", "path_template", "effect", "evidence", "confidence"},
				"properties": map[string]any{
					"operation_name": map[string]any{"type": "string"},
					"http_method": map[string]any{
						"type": "string",
						"enum": []string{"GET", "POST", "PUT", "PATCH", "DELETE"},
					},
					"path_template": map[string]any{
						"type":        "string",
						"description": "Path as documented, starting with /, path parameters as {braced} placeholders.",
					},
					"effect": map[string]any{
						"type": "string",
						"enum": []string{
							docproposal.EffectRead,
							docproposal.EffectReversible,
							docproposal.EffectIrreversible,
							docproposal.EffectCommercial,
							docproposal.EffectNotify,
							docproposal.EffectConfig,
							docproposal.EffectBatchSubmit,
						},
					},
					"description": map[string]any{"type": "string"},
					"evidence": map[string]any{
						"type":        "string",
						"description": "Verbatim quote from the submitted document that this operation is read from.",
					},
					"confidence": map[string]any{"type": "string", "enum": []string{"LOW", "MEDIUM", "HIGH"}},
					"concern": map[string]any{
						"type":        "string",
						"description": "Anything the human reviewer should check. Empty string if nothing.",
					},
				},
			},
		},
	},
}

type rawResult struct {
	DetectedAuth    string `json:"detected_auth"`
	DetectedBaseURL string `json:"detected_base_url"`
	Summary         string `json:"summary"`
	Operations      []struct {
		OperationName string `json:"operation_name"`
		HTTPMethod    string `json:"http_method"`
		PathTemplate  string `json:"path_template"`
		Effect        string `json:"effect"`
		Description   string `json:"description"`
		Evidence      string `json:"evidence"`
		Confidence    string `json:"confidence"`
		Concern       string `json:"concern"`
	} `json:"operations"`
}

func (a *Analyser) Analyse(ctx context.Context, in docproposal.AnalyseInput) (*docproposal.AnalyseResult, error) {
	ctx, cancel := context.WithTimeout(ctx, analysisTimeout)
	defer cancel()

	var context strings.Builder
	context.WriteString("Provider slug: ")
	context.WriteString(in.ProviderName)
	if in.BaseURL != "" {
		context.WriteString("\nConfigured base URL: ")
		context.WriteString(in.BaseURL)
	}
	context.WriteString("\n\nThe provider's API documentation follows.\n\n---\n\n")
	context.WriteString(in.Document)

	adaptive := anthropic.ThinkingConfigAdaptiveParam{}

	// Streamed: a long document with adaptive thinking runs well past a
	// non-streaming HTTP timeout, and the output can be large when a document
	// describes dozens of operations.
	stream := a.client.Messages.NewStreaming(ctx, anthropic.MessageNewParams{
		Model:     Model,
		MaxTokens: 64000,
		Thinking:  anthropic.ThinkingConfigParamUnion{OfAdaptive: &adaptive},
		System: []anthropic.TextBlockParam{{
			Text: systemPrompt,
			// The system prompt is identical on every analysis, so caching it
			// costs nothing and saves re-billing it per document.
			CacheControl: anthropic.NewCacheControlEphemeralParam(),
		}},
		OutputConfig: anthropic.OutputConfigParam{
			Format: anthropic.JSONOutputFormatParam{Schema: proposalSchema},
		},
		Messages: []anthropic.MessageParam{
			anthropic.NewUserMessage(anthropic.NewTextBlock(context.String())),
		},
	})

	var msg anthropic.Message
	for stream.Next() {
		if err := msg.Accumulate(stream.Current()); err != nil {
			return nil, fmt.Errorf("documentation analysis failed while reading the response: %w", err)
		}
	}
	if err := stream.Err(); err != nil {
		return nil, fmt.Errorf("documentation analysis failed: %w", err)
	}

	// A refusal is a real outcome, not an error to swallow: it means the model
	// declined, and the operator needs to know that rather than see an empty
	// proposal that looks like "this document contains no operations".
	if msg.StopReason == anthropic.StopReasonRefusal {
		return nil, fmt.Errorf("the model declined to analyse this document: %s", msg.StopDetails.Explanation)
	}
	if msg.StopReason == anthropic.StopReasonMaxTokens {
		return nil, fmt.Errorf("the analysis was cut short by the output limit — paste a smaller section of the documentation")
	}

	var text strings.Builder
	for _, block := range msg.Content {
		if tb, ok := block.AsAny().(anthropic.TextBlock); ok {
			text.WriteString(tb.Text)
		}
	}

	var raw rawResult
	if err := json.Unmarshal([]byte(text.String()), &raw); err != nil {
		return nil, fmt.Errorf("the analysis did not return a usable proposal: %w", err)
	}

	out := &docproposal.AnalyseResult{
		DetectedAuth:    raw.DetectedAuth,
		DetectedBaseURL: raw.DetectedBaseURL,
		Summary:         raw.Summary,
	}
	for _, op := range raw.Operations {
		out.Operations = append(out.Operations, docproposal.ProposedOperation{
			OperationName: strings.TrimSpace(op.OperationName),
			HTTPMethod:    strings.ToUpper(strings.TrimSpace(op.HTTPMethod)),
			PathTemplate:  strings.TrimSpace(op.PathTemplate),
			Effect:        strings.TrimSpace(op.Effect),
			// Derived here, from the classification — never read from the model.
			IsRetryable: docproposal.RetryableFor(strings.TrimSpace(op.Effect)),
			Description: op.Description,
			Evidence:    op.Evidence,
			Confidence:  strings.ToUpper(strings.TrimSpace(op.Confidence)),
			Concern:     op.Concern,
		})
	}
	return out, nil
}
