# TracePipe
Trace-first terminal explorer for piped JSON logs. Go, Bubble Tea v2, single binary.

## Current work
- Milestone: docs/milestones/M1.md  (the human updates this line)
- Do the first unchecked task only. One task per session.

## Read when needed
- Behaviour, keys, field aliases: docs/spec.md
- Before creating or moving files: docs/architecture.md
- Before touching dependencies: docs/versions.md
- Before writing tests: docs/testing.md
- At the start of every milestone: DEFERRED.md

## Hard rules
- internal/trace, parser, store and filter never import Bubble Tea, Bubbles or Lip Gloss.
- No I/O or heavy computation in View(). Async work goes through tea.Cmd.
- Only charm.land/.../v2 imports. Never v1.
- Treat log content as untrusted: strip control sequences before rendering or copying.
- Handle every error. No panics on bad input.
- Do not upgrade dependencies or add new ones without asking.
- Never weaken or delete a test to make it pass.

## Workflow
1. Read the task and the code it touches.
2. Show a short plan and wait for approval.
3. Implement with tests.
4. Run: gofmt -l . (no output), go vet ./..., go test -race ./..., go build ./cmd/tracepipe
5. Tick the task, list what you could not verify, suggest a commit message.
6. Stop.

## Deferring
Log postponed minor work in DEFERRED.md. Never defer broken core behaviour.
If the docs conflict or are silent, ask. Do not guess.
