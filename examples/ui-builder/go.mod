module github.com/panyam/chakra/examples/ui-builder

go 1.26.11

toolchain go1.27.5

require (
	github.com/panyam/chakra v0.10.1
	github.com/panyam/mcpkit v0.8.39
)

require (
	github.com/bahlo/generic-list-go v0.2.0 // indirect
	github.com/buger/jsonparser v1.6.1 // indirect
	github.com/gorilla/websocket v1.5.4-0.20240701034025-d67f41855da4 // indirect
	github.com/invopop/jsonschema v0.14.0 // indirect
	github.com/panyam/gocurrent v0.1.8 // indirect
	github.com/panyam/goutils v0.1.21 // indirect
	github.com/panyam/servicekit v0.2.20 // indirect
	github.com/pb33f/ordered-map/v2 v2.3.1 // indirect
	github.com/santhosh-tekuri/jsonschema/v6 v6.0.3 // indirect
	github.com/yosida95/uritemplate/v3 v3.0.2 // indirect
	go.yaml.in/yaml/v3 v3.0.6 // indirect
	go.yaml.in/yaml/v4 v4.0.0 // indirect
	golang.org/x/net v0.65.0 // indirect
	golang.org/x/text v0.45.0 // indirect
	golang.org/x/time v0.16.0 // indirect
)

replace github.com/panyam/chakra => ../..

replace github.com/panyam/chakra/ext/files => ../../ext/files

replace github.com/panyam/chakra/ext/exec => ../../ext/exec

replace github.com/panyam/chakra/host => ../../host

replace github.com/panyam/chakra/surfaces => ../../surfaces

replace github.com/panyam/chakra/provider/anthropic => ../../provider/anthropic

replace github.com/panyam/chakra/store/gorm => ../../store/gorm

replace github.com/panyam/chakra/store/redis => ../../store/redis

replace github.com/panyam/chakra/ext/checkpoint => ../../ext/checkpoint

replace github.com/panyam/chakra/ext/lsp => ../../ext/lsp

replace github.com/panyam/chakra/ext/git => ../../ext/git

replace github.com/panyam/chakra/ext/agentsmd => ../../ext/agentsmd

replace github.com/panyam/chakra/ext/policy/cedar => ../../ext/policy/cedar
