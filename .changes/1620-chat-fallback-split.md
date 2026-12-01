### Changed

- Split `internal/handlers/chat/fallback.go` into same-package files by responsibility: account fallback orchestration, forward path, error/reset parsing, opencode refusal classification, token-saver context helpers, and protocol/body-shape detection. No behavior or contract change; all chat tests are unchanged.

Refs #1516
