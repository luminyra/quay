// Package testbackend is a gRPC server for quay's tests: a small service with
// google.api.http annotations, built from descriptors at run time so that no
// generated code is needed, with health and reflection services.
package testbackend

import (
	"context"
	"fmt"
	"net"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"google.golang.org/genproto/googleapis/api/annotations"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/reflection"
	reflectionpb "google.golang.org/grpc/reflection/grpc_reflection_v1"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
)

// Service is the name of the test service.
const Service = "test.v1.Echo"

// DescriptorSet returns the descriptor set of the test service, imports
// first, as protoc --include_imports writes it.
func DescriptorSet() *descriptorpb.FileDescriptorSet {
	set := &descriptorpb.FileDescriptorSet{}
	seen := map[string]bool{}
	var add func(protoreflect.FileDescriptor)
	add = func(f protoreflect.FileDescriptor) {
		if seen[f.Path()] {
			return
		}
		seen[f.Path()] = true
		for i := range f.Imports().Len() {
			add(f.Imports().Get(i).FileDescriptor)
		}
		set.File = append(set.File, protodesc.ToFileDescriptorProto(f))
	}
	add(file)
	return set
}

var file = build()

func build() protoreflect.FileDescriptor {
	str, i32 := descriptorpb.FieldDescriptorProto_TYPE_STRING, descriptorpb.FieldDescriptorProto_TYPE_INT32
	field := func(name string, n int32, t descriptorpb.FieldDescriptorProto_Type) *descriptorpb.FieldDescriptorProto {
		return &descriptorpb.FieldDescriptorProto{
			Name: new(name), Number: new(n), Type: t.Enum(), JsonName: new(name),
			Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
		}
	}
	method := func(name string, rule *annotations.HttpRule, stream bool) *descriptorpb.MethodDescriptorProto {
		options := &descriptorpb.MethodOptions{}
		proto.SetExtension(options, annotations.E_Http, rule)
		return &descriptorpb.MethodDescriptorProto{
			Name: new(name), InputType: new(".test.v1.Request"), OutputType: new(".test.v1.Reply"),
			ServerStreaming: new(stream), Options: options,
		}
	}
	get := func(path string) *annotations.HttpRule {
		return &annotations.HttpRule{Pattern: &annotations.HttpRule_Get{Get: path}}
	}
	say := get("/v1/echo/{text}")
	say.AdditionalBindings = []*annotations.HttpRule{{Pattern: &annotations.HttpRule_Post{Post: "/v1/echo"}, Body: "*"}}
	fd := &descriptorpb.FileDescriptorProto{
		Name: new("test/v1/echo.proto"), Package: new("test.v1"), Syntax: new("proto3"),
		Dependency: []string{"google/api/annotations.proto"},
		MessageType: []*descriptorpb.DescriptorProto{
			{Name: new("Request"), Field: []*descriptorpb.FieldDescriptorProto{field("text", 1, str), field("count", 2, i32)}},
			{Name: new("Reply"), Field: []*descriptorpb.FieldDescriptorProto{field("text", 1, str), field("backend", 2, str), field("headers", 3, str)}},
		},
		Service: []*descriptorpb.ServiceDescriptorProto{{Name: new("Echo"), Method: []*descriptorpb.MethodDescriptorProto{
			method("Say", say, false),
			method("Count", get("/v1/count/{count}"), true),
		}}},
	}
	f, err := protodesc.NewFile(fd, protoregistry.GlobalFiles)
	if err != nil {
		panic(err)
	}
	return f
}

// Message returns an empty test.v1.Request or test.v1.Reply.
func Message(name string) *dynamicpb.Message {
	return dynamicpb.NewMessage(file.Messages().ByName(protoreflect.Name(name)))
}

// Request returns a request with text.
func Request(text string) *dynamicpb.Message {
	m := Message("Request")
	m.Set(m.Descriptor().Fields().ByName("text"), protoreflect.ValueOfString(text))
	return m
}

// Field returns a string field of a message.
func Field(m *dynamicpb.Message, name string) string {
	return m.Get(m.Descriptor().Fields().ByName(protoreflect.Name(name))).String()
}

// Backend is a running test server.
type Backend struct {
	Name    string
	Address string
	// Calls counts the calls of the test service.
	Calls  atomic.Int64
	Health *health.Server
	server *grpc.Server
}

// Start serves the test service on a loopback port. Text "sleep" delays the
// reply, "hang" never replies, and "fail" answers UNAVAILABLE.
func Start(name string, opts ...grpc.ServerOption) (*Backend, error) {
	return StartOn("127.0.0.1:0", name, opts...)
}

// StartOn is Start on the given address.
func StartOn(address, name string, opts ...grpc.ServerOption) (*Backend, error) {
	l, err := net.Listen("tcp", address)
	if err != nil {
		return nil, err
	}
	b := &Backend{Name: name, Address: l.Addr().String(), server: grpc.NewServer(opts...), Health: health.NewServer()}
	b.server.RegisterService(&grpc.ServiceDesc{
		ServiceName: Service,
		HandlerType: (*any)(nil),
		Methods: []grpc.MethodDesc{{MethodName: "Say", Handler: func(_ any, ctx context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
			in := Message("Request")
			if err := dec(in); err != nil {
				return nil, err
			}
			b.Calls.Add(1)
			switch Field(in, "text") {
			case "sleep":
				select {
				case <-ctx.Done():
				case <-time.After(300 * time.Millisecond):
				}
			case "hang":
				<-ctx.Done()
				return nil, status.FromContextError(ctx.Err()).Err()
			case "fail":
				return nil, status.Error(codes.Unavailable, "asked to fail")
			}
			return b.reply(ctx, Field(in, "text")), nil
		}}},
		Streams: []grpc.StreamDesc{{StreamName: "Count", ServerStreams: true, Handler: func(_ any, stream grpc.ServerStream) error {
			in := Message("Request")
			if err := stream.RecvMsg(in); err != nil {
				return err
			}
			b.Calls.Add(1)
			n := in.Get(in.Descriptor().Fields().ByName("count")).Int()
			for i := range n {
				if err := stream.SendMsg(b.reply(stream.Context(), fmt.Sprint(i))); err != nil {
					return err
				}
			}
			return nil
		}}},
		Metadata: file.Path(),
	}, struct{}{})
	healthpb.RegisterHealthServer(b.server, b.Health)
	files := new(protoregistry.Files)
	for _, f := range []protoreflect.FileDescriptor{file, healthpb.File_grpc_health_v1_health_proto} {
		if err := files.RegisterFile(f); err != nil {
			return nil, err
		}
	}
	reflectionpb.RegisterServerReflectionServer(b.server, reflection.NewServerV1(reflection.ServerOptions{
		Services: b.server, DescriptorResolver: resolver{files},
	}))
	go func() { _ = b.server.Serve(l) }()
	return b, nil
}

// reply reports the identity, credential and trace headers the backend
// received.
func (b *Backend) reply(ctx context.Context, text string) *dynamicpb.Message {
	md, _ := metadata.FromIncomingContext(ctx)
	var headers []string
	for k, v := range md {
		if strings.HasPrefix(k, "x-") || strings.HasPrefix(k, "identity-") || k == "authorization" || k == "accept-language" || k == "traceparent" {
			headers = append(headers, k+"="+strings.Join(v, ","))
		}
	}
	slices.Sort(headers)
	out := Message("Reply")
	fields := out.Descriptor().Fields()
	out.Set(fields.ByName("text"), protoreflect.ValueOfString(text))
	out.Set(fields.ByName("backend"), protoreflect.ValueOfString(b.Name))
	out.Set(fields.ByName("headers"), protoreflect.ValueOfString(strings.Join(headers, "\n")))
	return out
}

// Close stops the server at once.
func (b *Backend) Close() { b.server.Stop() }

// resolver finds the test files first, then the linked ones.
type resolver struct{ files *protoregistry.Files }

func (r resolver) FindFileByPath(path string) (protoreflect.FileDescriptor, error) {
	if f, err := r.files.FindFileByPath(path); err == nil {
		return f, nil
	}
	return protoregistry.GlobalFiles.FindFileByPath(path)
}

func (r resolver) FindDescriptorByName(name protoreflect.FullName) (protoreflect.Descriptor, error) {
	if d, err := r.files.FindDescriptorByName(name); err == nil {
		return d, nil
	}
	return protoregistry.GlobalFiles.FindDescriptorByName(name)
}
