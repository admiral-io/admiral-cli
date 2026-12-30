// Package admiraltest is the Admiral API as the CLI sees it, for tests. It
// answers any RPC on any Admiral service with a response built from the
// proto descriptors, so it needs no fixture: a new field, oneof branch or
// enum value is served the day the SDK has it.
//
// A Shape says how the response is filled: sparse (the response's own
// fields set, every message under them empty, as a resource the server
// filled only partly), every field set once per oneof branch with enums and
// booleans cycling, or every list empty. A response with nothing in it at
// all breaks the API's contract, so no shape sends one.
package admiraltest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"buf.build/go/protovalidate"
	"google.golang.org/genproto/googleapis/api/annotations"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// Shape is one way of filling a response.
type Shape struct {
	sparse     bool // only the response's own fields set, every message under them empty
	branch     int  // which oneof branch, enum value and boolean to pick
	emptyLists bool // every repeated and map field left empty
	planned    bool // an open changeset whose plan waits to be applied
}

func (s Shape) String() string {
	switch {
	case s.sparse:
		return "sparse"
	case s.planned:
		return "planned"
	case s.emptyLists:
		return fmt.Sprintf("branch-%d-empty-lists", s.branch)
	}

	return fmt.Sprintf("branch-%d", s.branch)
}

// Shapes is every shape worth sending: sparse, each branch, and one with
// empty lists. The branch count covers the widest oneof and the enums
// commands switch on. Setting every field makes every run one that was applied,
// so a plan that still waits has its own.
func Shapes() []Shape {
	out := []Shape{{sparse: true, emptyLists: true}}
	for b := range 8 {
		out = append(out, Shape{branch: b})
	}

	return append(out, Shape{branch: 1, emptyLists: true}, Shape{branch: 1, planned: true})
}

// Server answers any RPC on any Admiral service with its current shape,
// after checking the request against its protovalidate rules, so a request
// name that breaks its proto pattern fails as the real API would fail it.
type Server struct {
	addr      string
	current   atomic.Pointer[Shape]
	validator protovalidate.Validator
}

// Start serves on a loopback port until the test ends, answering sparse
// until Respond says otherwise.
func Start(t testing.TB) *Server {
	t.Helper()

	v, err := protovalidate.New()
	if err != nil {
		t.Fatalf("admiraltest: validator: %v", err)
	}

	s := &Server{validator: v}
	s.current.Store(&Shape{sparse: true, emptyLists: true})

	lis, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("admiraltest: listen: %v", err)
	}

	srv := grpc.NewServer(grpc.UnknownServiceHandler(s.handle))
	go func() { _ = srv.Serve(lis) }()

	t.Cleanup(srv.Stop)

	s.addr = lis.Addr().String()

	return s
}

// Addr is the host:port to pass as --server, with --plaintext.
func (s *Server) Addr() string { return s.addr }

// Respond makes every later call answer with shape.
func (s *Server) Respond(shape Shape) { s.current.Store(&shape) }

func (s *Server) handle(_ any, stream grpc.ServerStream) error {
	full, ok := grpc.MethodFromServerStream(stream)
	if !ok {
		return errors.New("no method")
	}

	svc, method, _ := strings.Cut(strings.TrimPrefix(full, "/"), "/")

	d, err := protoregistry.GlobalFiles.FindDescriptorByName(protoreflect.FullName(svc))
	if err != nil {
		return err
	}

	sd, ok := d.(protoreflect.ServiceDescriptor)
	if !ok {
		return fmt.Errorf("%s is not a service", svc)
	}

	md := sd.Methods().ByName(protoreflect.Name(method))
	if md == nil {
		return fmt.Errorf("no method %s", full)
	}

	in, err := protoregistry.GlobalTypes.FindMessageByName(md.Input().FullName())
	if err != nil {
		return err
	}

	for {
		req := in.New().Interface()
		if err := stream.RecvMsg(req); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}

			return err
		}

		if err := s.validator.Validate(req); err != nil {
			return status.Error(codes.InvalidArgument, err.Error())
		}

		if !md.IsStreamingClient() {
			break
		}
	}

	mt, err := protoregistry.GlobalTypes.FindMessageByName(md.Output().FullName())
	if err != nil {
		return err
	}

	out := mt.New()
	fill(out, *s.current.Load(), 0)

	return stream.SendMsg(out.Interface())
}

// waiting is what the planned shape fills differently: a changeset that is open
// and up to date, and a run that is planned and nothing more. Zero leaves the
// field unset.
var waiting = map[protoreflect.FullName]protoreflect.EnumNumber{
	"admiral.api.changeset.v1.ChangeSet.status":  1, // OPEN
	"admiral.api.changeset.v1.ChangeSet.outcome": 0,
	"admiral.api.changeset.v1.ChangeSet.behind":  0,
	"admiral.api.run.v1.PlanPhase.status":        3, // SUCCEEDED
	"admiral.api.run.v1.Run.apply":               0,
	"admiral.api.run.v1.Run.replaced_by_run_id":  0,
}

// fill sets m's fields for s. Recursion stops at a depth that covers every
// nesting a command reads without walking self-referencing messages forever.
func fill(m protoreflect.Message, s Shape, depth int) {
	if depth > 6 || (s.sparse && depth > 0) {
		return
	}

	if wellKnown(m, s) {
		return
	}

	fields := m.Descriptor().Fields()
	for i := range fields.Len() {
		f := fields.Get(i)
		// A oneof takes each branch in turn, and every n+1th shape none, which
		// is how an infra agent's assignment arrives without Kubernetes settings.
		if o := f.ContainingOneof(); o != nil && !o.IsSynthetic() {
			if pick := s.branch % (o.Fields().Len() + 1); pick == o.Fields().Len() || o.Fields().Get(pick) != f {
				continue
			}
		}

		if n, ok := waiting[f.FullName()]; ok && s.planned {
			if n != 0 {
				m.Set(f, protoreflect.ValueOfEnum(n))
			}

			continue
		}

		switch {
		case f.IsList():
			if s.emptyLists {
				continue
			}

			l := m.NewField(f).List()
			for i := range 2 {
				if f.Message() != nil {
					e := l.NewElement()
					fill(e.Message(), s, depth+1)

					if i == 1 {
						rename(e.Message())
					}

					l.Append(e)

					continue
				}

				v := scalar(f, s)
				if i == 1 {
					v = second(v)
				}

				l.Append(v)
			}

			m.Set(f, protoreflect.ValueOfList(l))
		case f.IsMap():
			if s.emptyLists {
				continue
			}

			mp := m.NewField(f).Map()

			v := scalar(f.MapValue(), s)
			if f.MapValue().Message() != nil {
				v = mp.NewValue()
				fill(v.Message(), s, depth+1)
			}

			mp.Set(scalar(f.MapKey(), s).MapKey(), v)
			m.Set(f, protoreflect.ValueOfMap(mp))
		case f.Message() != nil:
			v := m.NewField(f)
			fill(v.Message(), s, depth+1)
			m.Set(f, v)
		default:
			m.Set(f, scalar(f, s))
		}
	}
}

// rename gives a list's second element its own name and resource name, so
// a command that looks one up finds exactly one match, as it would on a
// real server.
func rename(m protoreflect.Message) {
	for _, field := range []protoreflect.Name{"resource_name", "name"} {
		f := m.Descriptor().Fields().ByName(field)
		if f == nil || f.Kind() != protoreflect.StringKind || f.IsList() {
			continue
		}

		name := m.Get(f).String()

		switch {
		case strings.HasSuffix(name, "000000000001"):
			name = strings.TrimSuffix(name, "1") + "2"
		case name == "x" || strings.HasSuffix(name, "/x"):
			name = strings.TrimSuffix(name, "x") + "y"
		default:
			name = "y"
		}

		m.Set(f, protoreflect.ValueOfString(name))
	}
}

// resourceName fills a resource name from its first pattern, each
// segment a value its proto pattern accepts: projects/x/environments/x,
// .../changesets/cs-000000000001. A message that is no resource gets "x".
func resourceName(md protoreflect.MessageDescriptor) string {
	res, ok := proto.GetExtension(md.Options(), annotations.E_Resource).(*annotations.ResourceDescriptor)
	if !ok || res == nil || len(res.GetPattern()) == 0 {
		return "x"
	}

	return patternVar.ReplaceAllStringFunc(res.GetPattern()[0], func(v string) string {
		switch v = strings.Trim(v, "{}"); v {
		case "revision":
			return "1"
		case "tag":
			return "latest"
		}

		if p, ok := idPrefixes[v]; ok && typedSegment[v] {
			return p + "-000000000001"
		}

		return "x"
	})
}

var patternVar = regexp.MustCompile(`\{[a-z_]+\}`)

// typedSegment are the collections whose names are ids, not short names.
var typedSegment = map[string]bool{"changeset": true, "run": true, "job": true, "user": true, "version": true, "invitation": true, "grant": true}

// wellKnown fills the types whose meaning is in their value, so a
// timestamp is a time and a struct holds a value.
func wellKnown(m protoreflect.Message, s Shape) bool {
	var v proto.Message

	switch m.Descriptor().FullName() {
	case "google.protobuf.Timestamp":
		v = timestamppb.New(time.Date(2026, 10, 25, 12, 0, 0, 0, time.UTC))
	case "google.protobuf.Duration":
		v = durationpb.New(time.Minute)
	case "google.protobuf.FieldMask":
		v = &fieldmaskpb.FieldMask{Paths: []string{"name"}}
	case "google.protobuf.Struct":
		v, _ = structpb.NewStruct(map[string]any{"a": map[string]any{"b": []any{"c", float64(s.branch)}}})
	case "google.protobuf.Value":
		v = []*structpb.Value{
			structpb.NewStringValue("x"), structpb.NewNullValue(), structpb.NewNumberValue(1),
			structpb.NewBoolValue(true), structpb.NewListValue(&structpb.ListValue{}),
		}[s.branch%5]
	case "google.protobuf.ListValue":
		v, _ = structpb.NewList([]any{"x", 1.0})
	case "google.protobuf.Any":
		return true
	default:
		return false
	}

	src := v.ProtoReflect()
	src.Range(func(f protoreflect.FieldDescriptor, val protoreflect.Value) bool {
		m.Set(m.Descriptor().Fields().ByNumber(f.Number()), val)
		return true
	})

	return true
}

func scalar(f protoreflect.FieldDescriptor, s Shape) protoreflect.Value {
	switch f.Kind() {
	case protoreflect.StringKind:
		return protoreflect.ValueOfString(stringFor(f))
	case protoreflect.BoolKind:
		return protoreflect.ValueOfBool(s.branch%2 == 1)
	case protoreflect.EnumKind:
		vals := f.Enum().Values()
		return protoreflect.ValueOfEnum(vals.Get(s.branch % vals.Len()).Number())
	case protoreflect.BytesKind:
		return protoreflect.ValueOfBytes([]byte("x"))
	case protoreflect.FloatKind:
		return protoreflect.ValueOfFloat32(1.5)
	case protoreflect.DoubleKind:
		return protoreflect.ValueOfFloat64(1.5)
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind:
		return protoreflect.ValueOfInt32(int32(s.branch + 1))
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind:
		return protoreflect.ValueOfUint32(uint32(s.branch + 1))
	case protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		return protoreflect.ValueOfUint64(uint64(s.branch + 1))
	default:
		return protoreflect.ValueOfInt64(int64(s.branch + 1))
	}
}

// idPrefixes are the typed id prefixes, keyed by the field or message they
// name, so a command that checks an id's kind accepts the response's.
var idPrefixes = map[string]string{
	"project": "prj", "environment": "env", "agent": "agt", "change_set": "cs", "changeset": "cs",
	"run": "run", "revision": "rev", "job": "job", "service_account": "sa", "user": "usr",
	"organization": "org", "assignment": "asg", "group": "grp", "issuer": "iss", "credential": "cred", "grant": "agg",
	"template": "cmp", "component": "cmp", "version": "ver", "api_key": "key", "key": "key",
	"source": "src", "integration": "int", "connection": "con", "invitation": "inv",
	"original": "cs", "revert": "cs", "successor": "cmp", "owner": "usr",
}

func stringFor(f protoreflect.FieldDescriptor) string {
	name := string(f.Name())
	switch {
	case name == "next_page_token":
		// A real list ends; a token on every page would page forever.
		return ""
	case name == "id":
		return typedID(snake(string(f.ContainingMessage().Name())))
	case name == "resource_name":
		return resourceName(f.ContainingMessage())
	case name == "name" && f.ContainingMessage().Fields().ByName("resource_name") != nil:
		rn := resourceName(f.ContainingMessage())
		return rn[strings.LastIndexByte(rn, '/')+1:]
	case strings.HasSuffix(name, "_id"):
		return typedID(strings.TrimSuffix(name, "_id"))
	case strings.HasSuffix(name, "_json"):
		return `{"a":{"b":[1,"x",null]},"c":"d"}`
	case name == "digest" || strings.HasSuffix(name, "_digest"):
		return "sha256:" + strings.Repeat("ab", 32)
	case strings.Contains(name, "email"):
		return "x@example.com"
	case strings.Contains(name, "url") || strings.Contains(name, "uri"):
		return "https://example.com/x"
	case strings.Contains(name, "version"):
		return "1.2.3"
	}

	return "x"
}

// typedID is an id for kind, matched by its last word so latest_run and
// original take run- and cs-.
func typedID(kind string) string {
	for k := kind; k != ""; {
		if p, ok := idPrefixes[k]; ok {
			return p + "-000000000001"
		}

		_, rest, ok := strings.Cut(k, "_")
		if !ok {
			break
		}

		k = rest
	}

	return "x-000000000001"
}

// second is a list's second scalar, distinct from the first, since many
// lists must hold unique items.
func second(v protoreflect.Value) protoreflect.Value {
	str, ok := v.Interface().(string)
	if !ok {
		return v
	}

	switch {
	case strings.HasSuffix(str, "1"):
		str = strings.TrimSuffix(str, "1") + "2"
	case strings.HasSuffix(str, "ab"):
		str = strings.TrimSuffix(str, "ab") + "cd"
	default:
		str += "-2"
	}

	return protoreflect.ValueOfString(str)
}

func snake(camel string) string {
	var b strings.Builder

	for i, r := range camel {
		if r >= 'A' && r <= 'Z' {
			if i > 0 {
				b.WriteByte('_')
			}

			r += 'a' - 'A'
		}

		b.WriteRune(r)
	}

	return b.String()
}
