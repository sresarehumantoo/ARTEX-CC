## What

<!-- One sentence: what does this PR do? -->

## Why

<!-- Why is this change needed? Link issues if applicable. -->

## Test plan

<!-- How did you verify this works? -->

## Checklist

- [ ] `go build ./...` passes
- [ ] `go vet ./...` passes
- [ ] `go test ./...` passes
- [ ] `make ci` passes
- [ ] New tools registered (`tools/register.go`, or `cmd/artex-cc/main.go` and `mcpserver/switch.go` for traffic and evidence tools) with a `Category` from `tools.Categories`
- [ ] Store interface updated if new methods added
