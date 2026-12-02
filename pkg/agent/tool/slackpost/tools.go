// Package slackpost exposes the Slack-posting gollem tool available to
// event-driven Agent Jobs. The tool is hard-pinned to the Case's bound
// Slack channel; the LLM cannot pick an arbitrary channel ID. This is
// the only writer-side Slack surface a Job has access to.
package slackpost

import (
	"context"
	"fmt"

	"github.com/gollem-dev/gollem"
	"github.com/m-mizutani/goerr/v2"
	slackgo "github.com/slack-go/slack"

	"github.com/m-mizutani/hecatoncheires/pkg/agent/slackfmt"
	"github.com/m-mizutani/hecatoncheires/pkg/agent/tool"
)

// Poster is the narrow surface of slack.Service the slackpost tool depends
// on. Defined here so the package does not import the full service layer
// and we can mock it cleanly in tests.
type Poster interface {
	PostMessage(ctx context.Context, channelID string, blocks []slackgo.Block, text string) (string, error)
	PostThreadMessage(ctx context.Context, channelID string, threadTS string, blocks []slackgo.Block, text string) (string, error)
}

// Deps groups the dependencies the slackpost tool needs.
type Deps struct {
	Poster Poster
	// ChannelID is the Slack channel ID bound to the current Case. The
	// tool always posts to this channel — the agent cannot select another.
	// Empty ChannelID makes the tool fail loudly at invocation time
	// (typically a draft-mode Case that never got a channel).
	ChannelID string
	// DefaultThreadTS is the thread the message defaults into when the agent
	// does not pass an explicit thread_ts. For thread-mode cases this is the
	// case's SlackThreadTS so Job output lands in the case thread rather than
	// at the monitored channel's root. Empty for channel-mode cases (posts go
	// to the channel root by default).
	DefaultThreadTS string
}

// Message styles accepted by the style argument.
const (
	// styleNormal posts the text as a regular message.
	styleNormal = "normal"
	// styleContext posts the text as a single Slack context block, which
	// renders in a smaller, muted font. Meant for brief notices.
	styleContext = "context"
)

// contextTextMaxLen is Slack's limit on the text of one context block
// element. Longer text is rejected rather than cut, so the agent can retry
// with the normal style instead of posting a truncated notice.
const contextTextMaxLen = 3000

// New builds the writer-side Slack tools available to Jobs.
func New(deps Deps) []gollem.Tool {
	return []gollem.Tool{
		&postToCaseChannelTool{deps: deps},
	}
}

type postToCaseChannelTool struct {
	deps Deps
}

func (t *postToCaseChannelTool) Spec() gollem.ToolSpec {
	return gollem.ToolSpec{
		Name: "slack__post_to_case_channel",
		Description: "Post a plain-text message to the Slack channel bound to the current case. " +
			"The channel ID is fixed by the runtime and cannot be changed by the agent. " +
			"To reply in an existing thread, pass thread_ts; omit it to post a top-level message. " +
			"Set style to \"context\" to post a brief notice in small, muted text.",
		Parameters: map[string]*gollem.Parameter{
			"text": {
				Type:        gollem.TypeString,
				Description: "Message text. " + slackfmt.ToolHint(),
				Required:    true,
			},
			"thread_ts": {
				Type: gollem.TypeString,
				Description: "Optional Slack thread parent timestamp. When set, the message is " +
					"posted as a thread reply. When omitted, the message is posted at the " +
					"channel root.",
			},
			"style": {
				Type: gollem.TypeString,
				Description: "Optional message style. \"normal\" (default) posts a regular message. " +
					"\"context\" posts the text in small, muted font (a Slack context block); use it " +
					"for short, low-importance notices such as status updates. Context text is " +
					"limited to 3000 characters.",
				Enum: []string{styleNormal, styleContext},
			},
		},
	}
}

func (t *postToCaseChannelTool) Run(ctx context.Context, args map[string]any) (map[string]any, error) {
	if t.deps.Poster == nil {
		return nil, goerr.New("slack poster is not configured")
	}
	if t.deps.ChannelID == "" {
		return nil, goerr.New("case has no Slack channel; cannot post")
	}

	text, _ := args["text"].(string)
	if text == "" {
		return nil, goerr.New("text is required")
	}

	threadTS := t.deps.DefaultThreadTS
	if v, ok := args["thread_ts"]; ok && v != nil {
		s, ok := v.(string)
		if !ok {
			return nil, goerr.New("thread_ts must be a string", goerr.V("type", fmt.Sprintf("%T", v)))
		}
		// Treat an empty string as "not provided": keep the default thread (the
		// case's thread) instead of overriding it to "" and posting at the
		// channel root. The schema already says omitting thread_ts posts at the
		// root, so a model that emits "" to mean "omitted" must not silently push
		// the reply out of the case thread.
		if s != "" {
			threadTS = s
		}
	}

	blocks, err := blocksForStyle(args, text)
	if err != nil {
		return nil, err
	}

	tool.Update(ctx, fmt.Sprintf("Posting to Slack channel %s...", t.deps.ChannelID))

	var ts string
	if threadTS != "" {
		ts, err = t.deps.Poster.PostThreadMessage(ctx, t.deps.ChannelID, threadTS, blocks, text)
	} else {
		ts, err = t.deps.Poster.PostMessage(ctx, t.deps.ChannelID, blocks, text)
	}
	if err != nil {
		return nil, goerr.Wrap(err, "failed to post to Slack",
			goerr.V("channel_id", t.deps.ChannelID),
			goerr.V("thread_ts", threadTS))
	}

	return map[string]any{
		"channel_id": t.deps.ChannelID,
		"thread_ts":  threadTS,
		"message_ts": ts,
	}, nil
}

// blocksForStyle returns the Block Kit blocks for the requested style. The
// normal style returns nil, so the text is posted as a plain message. In
// every style the text is also passed as the message's fallback text, which
// notifications and screen readers use.
func blocksForStyle(args map[string]any, text string) ([]slackgo.Block, error) {
	style := styleNormal
	if v, ok := args["style"]; ok && v != nil {
		s, ok := v.(string)
		if !ok {
			return nil, goerr.New("style must be a string", goerr.V("type", fmt.Sprintf("%T", v)))
		}
		// An empty string means "not provided", like thread_ts.
		if s != "" {
			style = s
		}
	}

	switch style {
	case styleNormal:
		return nil, nil
	case styleContext:
		if len([]rune(text)) > contextTextMaxLen {
			return nil, goerr.New("text is too long for the context style; shorten it or use the normal style",
				goerr.V("length", len([]rune(text))),
				goerr.V("max", contextTextMaxLen))
		}
		return []slackgo.Block{
			slackgo.NewContextBlock("",
				slackgo.NewTextBlockObject(slackgo.MarkdownType, text, false, false)),
		}, nil
	default:
		return nil, goerr.New("unknown style",
			goerr.V("style", style),
			goerr.V("allowed", []string{styleNormal, styleContext}))
	}
}
