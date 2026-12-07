# Long-lived services in NFlow

`supervisor.run` remains the finite fan-out action for child pipelines. Use the separate `supervisor.serve` action when one NFlow entrypoint owns several services that should stay alive together. Both actions are provided by the opt-in `nodes_supervisor` bundle; flows must include `@require nodes_supervisor`.

Each `supervisor.run` call accepts up to 100,000 child tasks and runs at most 256 at once. Results retain request order. These per-call limits bound fan-out while allowing larger task lists to run in batches.

## Declare the service graph

```nflow
@require nodes_supervisor
@pipeline backend_services
  supervisor.serve(
    services: [
      { id: "http", action: "thttp.listen", payload: .http_config },
      { id: "worker", action: "tworker.listen", depends_on: ["http"], enabled: .worker_enabled, payload: .worker_config }
    ]
  )
@end
```

The same shape is exercised end-to-end as a self-test fixture at
`extensions/nodes_supervisor/nflows/supervisor_serve.nflow`.

Call `pipeline.backend_services` with `http_config`, `worker_config`, and `worker_enabled`. Service IDs, action names, and dependencies are static and readable in NFlow; `enabled` may be a runtime boolean reference. Omitting `enabled` means enabled. A running service may not depend on a disabled service.

The compiler rejects a missing or non-literal service list, malformed service objects, duplicate IDs, unknown dependencies, dependency cycles, and unknown service fields before execution. The action repeats graph validation at runtime because callers may invoke it with typed values outside the NFlow compiler.

## Readiness and failure behavior

A service starts only after every declared dependency reports ready. Flow resolves every referenced action before starting the first service, then starts independent services concurrently. A service that returns, whether with an error or unexpectedly with `nil`, is a failure; Flow cancels its siblings and returns the first service error. A spontaneous `context.Canceled` from a child is not mistaken for parent-requested shutdown. Cancellation of the parent context is a clean shutdown.

The readiness contract lives in `compiler/contracts`: a long-lived action calls `contracts.SignalReady(ctx)` once its own startup has succeeded. It is a no-op when the action is invoked outside `supervisor.serve`. Current Transport integrations signal after HTTP bind, worker launch, cron schedule registration/start, bus/message subscription setup, mediator registration, or task-queue worker launch. No per-request, per-message, per-cycle, or retry-loop checks are added.

`supervisor.serve` waits for all children to finish after cancellation; it cannot forcibly stop a Go action that ignores its context. Each long-lived action must honor cancellation and complete its existing graceful shutdown. For example, the HTTP adapter performs its existing bounded graceful drain, and the service supervisor joins its action goroutines without introducing another transport cadence or poll loop.

## Cost and compatibility

Readiness is startup-only. The contract test measures zero allocations for repeated `SignalReady` calls after the one-shot signal has fired; that is not a claim that graph setup or the overall service supervisor is allocation-free. Service-graph maps, channels, resolver results, and goroutines are created at service startup, not on steady-state transport paths.

Keep the Flow compiler contract, supervisor action, and Transport adapters on compatible source revisions. Publish Flow before dependent Transport modules, then build or release consumers such as Jumalu against that compatible pair. Before publishing, verify the current module requirements and run integration tests across the participating checkouts. Do not retag or describe an existing release as containing later source changes; check the selected source and its tests.
