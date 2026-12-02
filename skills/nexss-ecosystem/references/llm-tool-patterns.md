# LLM tool patterns for NFlow

Use this when the active AI bundle derives function tools from NFlow metadata. Check the current bundle and host registry before treating an example as runnable.

## Contracts

- Expose a pipeline with both `:tool-schema` and `:tool-description`. The pipeline name becomes the model-facing function name; `ai.tool_specs` builds its provider declaration from the referenced `@schema`.
- Declare runtime request/response contracts in the pipeline signature: `@pipeline name(request: !InputSchema): !OutputSchema`. The named request is a lexical binding; `!` rejects undeclared fields at that boundary.
- Keep model arguments (`:tool-schema`) separate from internal pipeline input. Do not expose orchestration envelopes as tool arguments.
- Omit `json` tags when Flow's lowercased field name is the desired wire key. Use `validate` for value constraints; a field-level `!` requires key presence.
- Keep provider secrets in the environment. `api_key_env` is a variable name, never a key value.

The AI bundle-specific `:tool-schema=!SchemaName` sets `additionalProperties: false` on the model argument schema. It is not a pipeline request validator. See the [AI tool documentation](https://github.com/nexssp/ai/blob/main/nflows/README.md#function-tools-from-nflow-metadata) and [`tool_specs.go`](https://github.com/nexssp/ai/blob/main/nexssflow/tool_specs.go).

## Declare a tool

```nflow
@schema TaskRequest {
  task! string `validate:"min=1"`
}

@schema CountArguments {
  query! string `validate:"min=1"`
}

@schema ToolDispatch {
  task! string
  tool_call_id! string
  tool_name! string
  tool_arguments! string
}

@pipeline count_words(dispatch: !ToolDispatch)
  :tool-schema=!CountArguments
  :tool-description="Count words in the supplied query."
  # Compose the registered implementation here.
@end
```

`CountArguments` is what the model sees; `ToolDispatch` is the internal envelope used by the dispatcher. Keep their responsibilities separate.

## Build specs and choose a tool

```nflow
@pipeline choose_tool(request: !TaskRequest)
  ai.tool_specs
  -> {
      user: request.task,
      system: "Choose one tool; do not answer until it runs.",
      tools: .ai_tool_specs,
      tool_choice: "required",
      max_tokens: 256
    }
  -> llm.assistant
  -> { request.task, tool_calls, model }
@end
```

`{ request.task, tool_calls, model }` is the verified compact form: `request.task` infers the output key `task` from the typed request, while bare `tool_calls` and `model` copy fields from the current model response. Prefer this over aliases and field-by-field copies. Do not use `{ request.task, selection.tool_calls, model }`: projection shorthand from an arbitrary `as` binding such as `selection.tool_calls` is rejected by current Flow. Use the typed request root or current-payload fields. See the [implementation-backed language reference](https://github.com/nexssp/flow/blob/main/docs/language-reference.md#actions-arguments-and-data) and [projection fixture](https://github.com/nexssp/flow/blob/main/extensions/projection/nflows/typed_input_path_roots.nflow).

## Dispatch safely

1. Require exactly one tool call before indexing it.
2. Allowlist the returned function name before routing to a pipeline.
3. Validate or parse its arguments against that tool's schema at the dispatch boundary.
4. Preserve the original task, call ID, function name, and argument payload for the result turn.

## Complete the tool-call round trip

After the tool runs, send the model the original request, its tool-call envelope, and the matching result. This preserves the context needed for a final answer. The example declares its workflow-local symbols; `llm.assistant` must be configured for the active host.

```nflow
@symbols message_roles { system, user, assistant, tool }
@symbols task_modes { tool }

@pipeline finish_tool
  noop as tool
  -> {
      messages: [
        { role: message_roles.system, content: "Answer the original request using the tool result. Be concise and do not invent results." },
        { role: message_roles.user, content: tool.task },
        { role: message_roles.assistant, tool_calls: [{ id: tool.tool_call_id, type: "function", function: { name: tool.tool_name, arguments: tool.tool_arguments } }] },
        { role: message_roles.tool, tool_call_id: tool.tool_call_id, name: tool.tool_name, content: tool.tool_result }
      ]
    } as prompt
  -> llm.assistant as answer
  -> {
      mode: task_modes.tool,
      task,
      tool,
      tool_call_id,
      tool_result,
      answer: answer.content,
      model: answer.model
    }
@end
```

Keep provider settings and host wiring application-specific; verify the current [AI bundle](https://github.com/nexssp/ai/tree/main/nexssflow) before adapting the pattern.
