# Integration Tests

Cross-component and API integration tests that run outside package-private Go directories belong here.

Go HTTP, WebSocket, room-admission, media-authorization, and compatibility integration tests currently live in-package (`backend/internal/server/*_test.go`, `backend/internal/compat/*_test.go`, `backend/internal/room/*_test.go`, `backend/desktop/*_test.go`) so they can test unexported helpers and participate directly in `go test ./...`.
