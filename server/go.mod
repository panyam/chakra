module github.com/panyam/chakra/server

go 1.26.11

toolchain go1.27.5

require (
	connectrpc.com/connect v1.19.2
	google.golang.org/protobuf v1.36.12
)

replace github.com/panyam/chakra => ../

replace github.com/panyam/chakra/host => ../host
