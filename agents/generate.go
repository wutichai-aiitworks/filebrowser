package agents

// hub.proto is vendored byte-for-byte from hyper/filebrowser-agent
// (proto/hub/v1/hub.proto, revision c4a6456); refresh it from there, then
// regenerate with protoc-gen-go and protoc-gen-go-grpc on PATH:
//
//go:generate protoc -I proto --go_out=. --go_opt=module=github.com/filebrowser/filebrowser/v2/agents --go_opt=Mhub/v1/hub.proto=github.com/filebrowser/filebrowser/v2/agents/hubpb --go-grpc_out=. --go-grpc_opt=module=github.com/filebrowser/filebrowser/v2/agents --go-grpc_opt=Mhub/v1/hub.proto=github.com/filebrowser/filebrowser/v2/agents/hubpb hub/v1/hub.proto
