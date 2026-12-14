package workbench

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"

	"github.com/cloudwego/eino/compose"
	"github.com/cloudwego/eino/schema"
)

const reviewMaxToolRounds = 3
const reviewMaxCallsPerRound = 6

type reviewAgentState struct {
	client               *http.Client
	endpoint, key, model string
	send                 func(reviewStreamEvent) error
	tools                *compose.ToolsNode
	messages             []reviewMessage
	definitions          []any
	answer               reviewMessage
	toolRounds           int
}

var reviewAgentGraph = sync.OnceValues(compileReviewAgentGraph)

func compileReviewAgentGraph() (compose.Runnable[*reviewAgentState, *reviewAgentState], error) {
	const modelNode, toolsNode = "deepseek", "review_tools"
	graph := compose.NewGraph[*reviewAgentState, *reviewAgentState]()
	if err := graph.AddLambdaNode(modelNode, compose.InvokableLambda(invokeReviewModel)); err != nil {
		return nil, err
	}
	if err := graph.AddLambdaNode(toolsNode, compose.InvokableLambda(executeReviewTools)); err != nil {
		return nil, err
	}
	if err := graph.AddEdge(compose.START, modelNode); err != nil {
		return nil, err
	}
	if err := graph.AddEdge(toolsNode, modelNode); err != nil {
		return nil, err
	}
	if err := graph.AddBranch(modelNode, compose.NewGraphBranch(
		func(_ context.Context, state *reviewAgentState) (string, error) {
			if len(state.answer.ToolCalls) == 0 {
				return compose.END, nil
			}
			return toolsNode, nil
		},
		map[string]bool{compose.END: true, toolsNode: true},
	)); err != nil {
		return nil, err
	}
	return graph.Compile(context.Background(), compose.WithNodeTriggerMode(compose.AnyPredecessor),
		compose.WithMaxRunSteps(2*reviewMaxToolRounds+3))
}

// runReviewAgent keeps the transaction snapshot and conversation local to this request.
func runReviewAgent(ctx context.Context, client *http.Client, endpoint, key, model string, input reviewRequest, closings []reviewClosing, send func(reviewStreamEvent) error) (reviewMessage, []reviewQuery, error) {
	messages, err := reviewAgentMessages(input, closings)
	if err != nil {
		return reviewMessage{}, nil, err
	}
	graph, err := reviewAgentGraph()
	if err != nil {
		return reviewMessage{}, nil, err
	}
	manager := reviewToolManager{dates: input.reviewRange, closings: closings}
	tools, definitions, err := manager.buildTools(ctx)
	if err != nil {
		return reviewMessage{}, nil, err
	}
	result, err := graph.Invoke(ctx, &reviewAgentState{
		client: client, endpoint: endpoint, key: key, model: model, send: send,
		tools: tools, messages: messages, definitions: definitions,
	})
	if err != nil {
		return reviewMessage{}, nil, err
	}
	return result.answer, manager.queries, nil
}

func invokeReviewModel(ctx context.Context, state *reviewAgentState) (*reviewAgentState, error) {
	choice := "auto"
	if state.toolRounds == reviewMaxToolRounds {
		// Keep a final model turn available after the last tool batch.
		choice = "none"
		state.messages[0].Content += " 工具查询次数已用完。用已有证据回答，明确指出仍无法核实的部分。"
	}
	response, err := sendDeepSeek(ctx, state.client, state.endpoint, state.key, state.model, state.messages, state.definitions, choice)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	message, err := readDeepSeekRound(response.Body, func(text string) error {
		return state.send(reviewStreamEvent{Type: "delta", Text: text})
	})
	if err != nil {
		return nil, err
	}
	if choice == "none" && len(message.ToolCalls) != 0 {
		return nil, errors.New("model requested a tool after query limit")
	}
	state.answer = message
	return state, nil
}

func executeReviewTools(ctx context.Context, state *reviewAgentState) (*reviewAgentState, error) {
	state.toolRounds++
	// Clear any provisional text before showing the query progress.
	if err := state.send(reviewStreamEvent{Type: "tools", Text: fmt.Sprintf("正在执行第 %d 批交易查询…", state.toolRounds)}); err != nil {
		return nil, err
	}
	message := &schema.Message{Role: schema.Assistant, Content: state.answer.Content}
	for _, call := range state.answer.ToolCalls {
		message.ToolCalls = append(message.ToolCalls, schema.ToolCall{ID: call.ID, Type: call.Type,
			Function: schema.FunctionCall{Name: call.Function.Name, Arguments: call.Function.Arguments}})
	}
	results, err := state.tools.Invoke(ctx, message)
	if err != nil {
		return nil, err
	}
	state.messages = append(state.messages, state.answer)
	for _, result := range results {
		state.messages = append(state.messages, reviewMessage{Role: string(result.Role), ToolCallID: result.ToolCallID, Content: result.Content})
	}
	return state, nil
}
