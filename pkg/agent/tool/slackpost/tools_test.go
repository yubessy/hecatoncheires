package slackpost_test

import (
	"context"
	"strings"
	"testing"

	"github.com/m-mizutani/goerr/v2"
	"github.com/m-mizutani/gt"
	slackgo "github.com/slack-go/slack"

	"github.com/m-mizutani/hecatoncheires/pkg/agent/slackfmt"
	"github.com/m-mizutani/hecatoncheires/pkg/agent/tool/slackpost"
)

type postCall struct {
	channelID string
	threadTS  string
	text      string
	blocks    []slackgo.Block
}

type mockPoster struct {
	posts []postCall
	resp  string
	err   error
}

func (m *mockPoster) PostMessage(ctx context.Context, channelID string, blocks []slackgo.Block, text string) (string, error) {
	m.posts = append(m.posts, postCall{channelID: channelID, text: text, blocks: blocks})
	if m.err != nil {
		return "", m.err
	}
	return m.resp, nil
}

func (m *mockPoster) PostThreadMessage(ctx context.Context, channelID string, threadTS string, blocks []slackgo.Block, text string) (string, error) {
	m.posts = append(m.posts, postCall{channelID: channelID, threadTS: threadTS, text: text, blocks: blocks})
	if m.err != nil {
		return "", m.err
	}
	return m.resp, nil
}

func TestPostToCaseChannel_TopLevel(t *testing.T) {
	p := &mockPoster{resp: "1234.5678"}
	tools := slackpost.New(slackpost.Deps{Poster: p, ChannelID: "C-CASE"})
	gt.Array(t, tools).Length(1).Required()

	out, err := tools[0].Run(context.Background(), map[string]any{
		"text": "hello",
	})
	gt.NoError(t, err).Required()
	gt.Array(t, p.posts).Length(1).Required()
	gt.String(t, p.posts[0].channelID).Equal("C-CASE")
	gt.String(t, p.posts[0].threadTS).Equal("")
	gt.String(t, p.posts[0].text).Equal("hello")
	gt.String(t, out["channel_id"].(string)).Equal("C-CASE")
	gt.String(t, out["message_ts"].(string)).Equal("1234.5678")
	gt.String(t, out["thread_ts"].(string)).Equal("")
}

func TestPostToCaseChannel_ThreadReply(t *testing.T) {
	p := &mockPoster{resp: "9999.0001"}
	tools := slackpost.New(slackpost.Deps{Poster: p, ChannelID: "C-CASE"})

	out, err := tools[0].Run(context.Background(), map[string]any{
		"text":      "reply",
		"thread_ts": "111.222",
	})
	gt.NoError(t, err).Required()
	gt.Array(t, p.posts).Length(1).Required()
	gt.String(t, p.posts[0].channelID).Equal("C-CASE")
	gt.String(t, p.posts[0].threadTS).Equal("111.222")
	gt.String(t, p.posts[0].text).Equal("reply")
	gt.String(t, out["thread_ts"].(string)).Equal("111.222")
	gt.String(t, out["message_ts"].(string)).Equal("9999.0001")
}

func TestPostToCaseChannel_DefaultThreadTS(t *testing.T) {
	// Thread-mode cases bind DefaultThreadTS so Job output lands in the case
	// thread without the agent having to pass thread_ts.
	p := &mockPoster{resp: "5555.0001"}
	tools := slackpost.New(slackpost.Deps{Poster: p, ChannelID: "C-MONITOR", DefaultThreadTS: "1700000000.000100"})

	out, err := tools[0].Run(context.Background(), map[string]any{"text": "job output"})
	gt.NoError(t, err).Required()
	gt.Array(t, p.posts).Length(1).Required()
	gt.String(t, p.posts[0].channelID).Equal("C-MONITOR")
	gt.String(t, p.posts[0].threadTS).Equal("1700000000.000100")
	gt.String(t, out["thread_ts"].(string)).Equal("1700000000.000100")
}

func TestPostToCaseChannel_ExplicitThreadOverridesDefault(t *testing.T) {
	p := &mockPoster{resp: "5555.0002"}
	tools := slackpost.New(slackpost.Deps{Poster: p, ChannelID: "C-MONITOR", DefaultThreadTS: "1700000000.000100"})

	out, err := tools[0].Run(context.Background(), map[string]any{"text": "x", "thread_ts": "1800000000.000999"})
	gt.NoError(t, err).Required()
	gt.Array(t, p.posts).Length(1).Required()
	gt.String(t, p.posts[0].threadTS).Equal("1800000000.000999")
	gt.String(t, out["thread_ts"].(string)).Equal("1800000000.000999")
}

func TestPostToCaseChannel_EmptyThreadKeepsDefault(t *testing.T) {
	// Regression: a model emitting thread_ts:"" (an empty string, meaning
	// "omitted") must NOT override DefaultThreadTS to "" and push the reply to
	// the channel root — that is how on-closed Job output escaped the case
	// thread. An empty string is treated as "not provided".
	p := &mockPoster{resp: "5555.0003"}
	tools := slackpost.New(slackpost.Deps{Poster: p, ChannelID: "C-MONITOR", DefaultThreadTS: "1700000000.000100"})

	out, err := tools[0].Run(context.Background(), map[string]any{"text": "job output", "thread_ts": ""})
	gt.NoError(t, err).Required()
	gt.Array(t, p.posts).Length(1).Required()
	// Posted as a thread reply on the default thread, not at the channel root.
	gt.String(t, p.posts[0].channelID).Equal("C-MONITOR")
	gt.String(t, p.posts[0].threadTS).Equal("1700000000.000100")
	gt.String(t, out["thread_ts"].(string)).Equal("1700000000.000100")
}

func TestPostToCaseChannel_RejectsMissingChannel(t *testing.T) {
	p := &mockPoster{}
	tools := slackpost.New(slackpost.Deps{Poster: p, ChannelID: ""})
	_, err := tools[0].Run(context.Background(), map[string]any{"text": "x"})
	gt.Error(t, err)
	gt.Array(t, p.posts).Length(0)
}

func TestPostToCaseChannel_RejectsEmptyText(t *testing.T) {
	p := &mockPoster{}
	tools := slackpost.New(slackpost.Deps{Poster: p, ChannelID: "C"})
	_, err := tools[0].Run(context.Background(), map[string]any{"text": ""})
	gt.Error(t, err)
	gt.Array(t, p.posts).Length(0)
}

func TestPostToCaseChannel_NoChannelParameter(t *testing.T) {
	// The tool spec must NOT accept a channel parameter — the channel is
	// pinned by the runtime. Lock this so a future contributor cannot
	// silently widen the surface.
	p := &mockPoster{}
	tools := slackpost.New(slackpost.Deps{Poster: p, ChannelID: "C"})
	spec := tools[0].Spec()
	_, hasChannel := spec.Parameters["channel_id"]
	gt.Bool(t, hasChannel).False()
	_, hasChannel2 := spec.Parameters["channel"]
	gt.Bool(t, hasChannel2).False()
}

func TestPostToCaseChannel_TextArgumentStatesTheSlackSyntax(t *testing.T) {
	// The Job agent composes this argument itself, and the text goes to Slack
	// unchanged. Without the rules on the argument, a model that writes Markdown
	// puts headings and pipe tables into the channel as literal characters.
	p := &mockPoster{}
	tools := slackpost.New(slackpost.Deps{Poster: p, ChannelID: "C"})
	text := tools[0].Spec().Parameters["text"]
	gt.Value(t, text).NotNil().Required()
	gt.String(t, text.Description).Contains(slackfmt.ToolHint())
}

func TestPostToCaseChannel_PropagatesError(t *testing.T) {
	sentinel := goerr.New("slack failed")
	p := &mockPoster{err: sentinel}
	tools := slackpost.New(slackpost.Deps{Poster: p, ChannelID: "C"})
	_, err := tools[0].Run(context.Background(), map[string]any{"text": "x"})
	gt.Error(t, err).Is(sentinel)
}

func TestPostToCaseChannel_DefaultStylePostsPlainText(t *testing.T) {
	for _, args := range []map[string]any{
		{"text": "hello"},
		{"text": "hello", "style": "normal"},
		{"text": "hello", "style": ""},
		{"text": "hello", "style": nil},
	} {
		p := &mockPoster{resp: "1.1"}
		tools := slackpost.New(slackpost.Deps{Poster: p, ChannelID: "C"})
		_, err := tools[0].Run(context.Background(), args)
		gt.NoError(t, err).Required()
		gt.Array(t, p.posts).Length(1).Required()
		gt.Value(t, len(p.posts[0].blocks)).Equal(0)
		gt.String(t, p.posts[0].text).Equal("hello")
	}
}

func TestPostToCaseChannel_ContextStylePostsAContextBlock(t *testing.T) {
	p := &mockPoster{resp: "2.2"}
	tools := slackpost.New(slackpost.Deps{Poster: p, ChannelID: "C", DefaultThreadTS: "100.200"})

	out, err := tools[0].Run(context.Background(), map[string]any{
		"text":  "Checked: no update",
		"style": "context",
	})
	gt.NoError(t, err).Required()
	gt.Array(t, p.posts).Length(1).Required()
	post := p.posts[0]
	gt.String(t, post.threadTS).Equal("100.200")
	// The text stays as the fallback for notifications.
	gt.String(t, post.text).Equal("Checked: no update")
	gt.Array(t, post.blocks).Length(1).Required()
	ctxBlock, ok := post.blocks[0].(*slackgo.ContextBlock)
	gt.Bool(t, ok).True().Required()
	gt.Array(t, ctxBlock.ContextElements.Elements).Length(1).Required()
	elem, ok := ctxBlock.ContextElements.Elements[0].(*slackgo.TextBlockObject)
	gt.Bool(t, ok).True().Required()
	gt.String(t, elem.Type).Equal(slackgo.MarkdownType)
	gt.String(t, elem.Text).Equal("Checked: no update")
	gt.String(t, out["message_ts"].(string)).Equal("2.2")
}

func TestPostToCaseChannel_ContextStyleAtChannelRoot(t *testing.T) {
	p := &mockPoster{resp: "3.3"}
	tools := slackpost.New(slackpost.Deps{Poster: p, ChannelID: "C"})

	_, err := tools[0].Run(context.Background(), map[string]any{"text": "note", "style": "context"})
	gt.NoError(t, err).Required()
	gt.Array(t, p.posts).Length(1).Required()
	gt.String(t, p.posts[0].threadTS).Equal("")
	gt.Array(t, p.posts[0].blocks).Length(1)
}

func TestPostToCaseChannel_ContextStyleRejectsOverlongText(t *testing.T) {
	p := &mockPoster{}
	tools := slackpost.New(slackpost.Deps{Poster: p, ChannelID: "C"})

	_, err := tools[0].Run(context.Background(), map[string]any{
		"text":  strings.Repeat("a", 3001),
		"style": "context",
	})
	gt.Error(t, err)
	gt.Array(t, p.posts).Length(0)

	_, err = tools[0].Run(context.Background(), map[string]any{
		"text":  strings.Repeat("a", 3000),
		"style": "context",
	})
	gt.NoError(t, err)
	gt.Array(t, p.posts).Length(1)
}

func TestPostToCaseChannel_RejectsUnknownStyle(t *testing.T) {
	p := &mockPoster{}
	tools := slackpost.New(slackpost.Deps{Poster: p, ChannelID: "C"})

	_, err := tools[0].Run(context.Background(), map[string]any{"text": "x", "style": "header"})
	gt.Error(t, err)
	_, err = tools[0].Run(context.Background(), map[string]any{"text": "x", "style": 1})
	gt.Error(t, err)
	gt.Array(t, p.posts).Length(0)
}

func TestPostToCaseChannel_StyleParameterListsItsValues(t *testing.T) {
	tools := slackpost.New(slackpost.Deps{Poster: &mockPoster{}, ChannelID: "C"})
	style := tools[0].Spec().Parameters["style"]
	gt.Value(t, style).NotNil().Required()
	gt.Bool(t, style.Required).False()
	gt.Array(t, style.Enum).Equal([]string{"normal", "context"})
}
