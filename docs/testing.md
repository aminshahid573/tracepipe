# Testing

| Layer | Protects |
|---|---|
| Unit | aliases, ANSI strip, long lines, multiline, ring wraparound, index eviction, tree math, filter parsing |
| Fixtures and golden | real log formats in testdata/, UI snapshots |
| Model | send tea.KeyPressMsg to Update() without a TTY |
| End to end | piped stdin, EOF, missing TTY, SIGTERM, --demo |
| Fuzz | parser, ANSI stripper, filter expressions |

- Every feature and bug fix ships with tests for success and failure.
- go test -race needs cgo and a C compiler. Release builds use CGO_ENABLED=0.
- Golden files change only when the intended design changes.
