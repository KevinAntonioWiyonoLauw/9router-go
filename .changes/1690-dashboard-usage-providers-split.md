### Changed

- Split `internal/handlers/dashboard/usage_providers.go` into same-package files by provider: shared usage types and HTTP helpers, zed, deepseek, groq/commandcode, ollama, qoder/codebuddy, kiro, grok-cli, and antigravity. No behavior, endpoint, or payload-shape change; dashboard tests are unchanged and pass.

Refs #1516
