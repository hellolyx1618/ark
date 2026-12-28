package mcp

import (
	"context"
	"iter"

	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/session"
	"google.golang.org/genai"
)

// listContext 是调用 Toolset.Tools 时使用的最小 ReadonlyContext。
// MCP toolset 只把它当作 context.Context 使用，不读会话状态。
type listContext struct{ context.Context }

func (listContext) UserContent() *genai.Content          { return nil }
func (listContext) InvocationID() string                 { return "" }
func (listContext) AgentName() string                    { return "" }
func (listContext) UserID() string                       { return "" }
func (listContext) AppName() string                      { return "" }
func (listContext) SessionID() string                    { return "" }
func (listContext) Branch() string                       { return "" }
func (listContext) ReadonlyState() session.ReadonlyState { return emptyReadonlyState{} }

type emptyReadonlyState struct{}

func (emptyReadonlyState) Get(string) (any, error) { return nil, session.ErrStateKeyNotExist }
func (emptyReadonlyState) All() iter.Seq2[string, any] {
	return func(func(string, any) bool) {}
}

var _ agent.ReadonlyContext = listContext{}
