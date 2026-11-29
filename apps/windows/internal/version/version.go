// Package version 保存客户端版本与契约版本常量。
package version

// Version 是 Windows 客户端版本，可在构建时通过 -ldflags 覆盖。
var Version = "0.1.0-dev"

const (
	// APIMajorVersion 对应 openapi/openapi.yaml 的 version: "1.0" 大版本。
	APIMajorVersion = "1"
	// BridgeVersion 对应 D-7 第二节的桥协议版本。
	BridgeVersion = 1
)
