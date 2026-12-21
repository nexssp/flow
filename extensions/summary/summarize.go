package summary

import (
	"context"

	"github.com/nexssp/kernel/action"
)

// SummarizeRequest is an NFlow source unit to summarize structurally.
type SummarizeRequest struct {
	Source   string `json:"source"`
	Name     string `json:"name,omitempty"`
	Profile  string `json:"profile,omitempty"`
	Comments bool   `json:"comments,omitempty"`
}

// SummarizeResult carries the structural summary and local pipeline count.
type SummarizeResult struct {
	Summary   string `json:"summary"`
	Pipelines int    `json:"pipelines"`
}

// SummarizeAction exposes NFlow structural summarization to any Flow workflow.
var SummarizeAction = action.New[SummarizeRequest, SummarizeResult]("flow.summarize", summarize).
	Description("Summarize NFlow declarations, includes, macros, pipeline signatures, and actions").
	Tag("flow", "nflow", "summary").
	Build()

func summarize(ctx context.Context, req SummarizeRequest) (SummarizeResult, error) {
	name := req.Name
	if name == "" {
		name = "<memory>.nflow"
	}
	out, pipelines, err := nflowSummary(ctx, []byte(req.Source), name, req.Profile, req.Comments)
	if err != nil {
		return SummarizeResult{}, err
	}
	return SummarizeResult{Summary: string(out), Pipelines: pipelines}, nil
}
