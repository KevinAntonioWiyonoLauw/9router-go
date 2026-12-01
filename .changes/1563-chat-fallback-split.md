### Changed

- Split `internal/handlers/chat/fallback.go` into same-package files by responsibility: account fallback orchestration, forward path, error/reset parsing, opencode refusal classification, token-saver context helpers, and protocol/body-shape detection. No production behavior or contract change; corrected a month-boundary expectation in `TestHandleMeStatusPayload`.

Refs #1516
