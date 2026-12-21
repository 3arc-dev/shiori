package wire

import (
	"strings"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
)

// Method binds the application operation to the actual generated message
// constructors. The application only registers the subset for its listener.
type Method struct {
	Name string
	Route
	Spec          connect.Spec
	Input, Output protoreflect.MessageType
}

var methods = make(map[string]*Method)
var paths = make(map[string]*Method)

func init() {
	for name, r := range Routes {
		fullName := strings.ReplaceAll(strings.TrimPrefix(r.Procedure, "/"), "/", ".")
		descriptor, err := protoregistry.GlobalFiles.FindDescriptorByName(protoreflect.FullName(fullName))
		if err != nil {
			panic(err)
		}
		md := descriptor.(protoreflect.MethodDescriptor)
		input, err := protoregistry.GlobalTypes.FindMessageByName(md.Input().FullName())
		if err != nil {
			panic(err)
		}
		output, err := protoregistry.GlobalTypes.FindMessageByName(md.Output().FullName())
		if err != nil {
			panic(err)
		}
		spec := connect.Spec{Procedure: r.Procedure, Schema: md, StreamType: connect.StreamTypeUnary}
		if md.IsStreamingServer() {
			spec.StreamType = connect.StreamTypeServer
		}
		m := &Method{Name: name, Route: r, Spec: spec, Input: input, Output: output}
		methods[name] = m
		paths[r.Procedure] = m
	}
}

func ByName(name string) *Method { return methods[name] }
func ByPath(path string) *Method { return paths[path] }
