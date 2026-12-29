module cel.dev/cel-go/codelab

go 1.26.10

require (
	cel.dev/cel-go v0.21.0
	github.com/golang/glog v1.2.4
	google.golang.org/genproto/googleapis/rpc v0.0.0-20240826202546-f6391c0de4c7
	google.golang.org/protobuf v1.36.10
)

require (
	cel.dev/expr v0.25.1 // indirect
	go.yaml.in/yaml/v3 v3.0.4 // indirect
	google.golang.org/genproto/googleapis/api v0.0.0-20240826202546-f6391c0de4c7 // indirect
)

replace cel.dev/cel-go => ../.
