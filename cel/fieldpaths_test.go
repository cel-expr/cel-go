package cel

import (
	"testing"

	"cel.dev/cel-go/common/types"

	tatpb "cel.dev/expr/conformance/proto3"
)

func TestFieldPathsForTestAllTypes(t *testing.T) {
	env, err := NewEnv(
		Types(&tatpb.TestAllTypes{}),
		Variable("t", ObjectType("cel.expr.conformance.proto3.NestedTestAllTypes")),
	)
	if err != nil {
		t.Fatalf("NewEnv() failed: %v", err)
	}

	p := env.CELTypeProvider()

	paths := fieldPathsForType(p, "t", ObjectType("cel.expr.conformance.proto3.NestedTestAllTypes"))

	tcs := []struct {
		path     string
		typeName string
		isLeaf   bool
	}{
		{
			path:     "t.payload.single_int64",
			typeName: "int",
			isLeaf:   true,
		},
		{
			path:     "t.payload.single_bytes",
			typeName: "bytes",
			isLeaf:   true,
		},
		{
			path:     "t.payload.standalone_enum",
			typeName: "int",
			isLeaf:   true,
		},
		{
			path:     "t.payload.single_bool",
			typeName: "bool",
			isLeaf:   true,
		},
		{
			path:     "t.payload.single_float",
			typeName: "double",
			isLeaf:   true,
		},
		{
			path:     "t.payload.repeated_double",
			typeName: "list(double)",
			isLeaf:   true,
		},
		{
			path:     "t.payload.single_timestamp",
			typeName: "google.protobuf.Timestamp",
			isLeaf:   true,
		},
		{
			path:     "t.payload.single_duration",
			typeName: "google.protobuf.Duration",
			isLeaf:   true,
		},
		{
			path:     "t.payload.single_any",
			typeName: "google.protobuf.Any",
			isLeaf:   true,
		},
		{
			path:     "t.payload.single_struct",
			typeName: "map(string, dyn)",
			isLeaf:   true,
		},
		{
			path:     "t.payload.list_value",
			typeName: "list(dyn)",
			isLeaf:   true,
		},
		{
			path:     "t.payload.single_value",
			typeName: "dyn",
			isLeaf:   true,
		},
		{
			path:     "t.payload.single_int32_wrapper",
			typeName: "wrapper(int)",
			isLeaf:   true,
		},
		{
			path:     "t.child",
			typeName: "cel.expr.conformance.proto3.NestedTestAllTypes",
			isLeaf:   false,
		},
		{
			path:     "t.payload.standalone_message",
			typeName: "cel.expr.conformance.proto3.TestAllTypes.NestedMessage",
			isLeaf:   false,
		},
		{
			path:     "t.payload.standalone_message.bb",
			typeName: "int",
			isLeaf:   true,
		},
		{
			path:     "t.payload.map_string_message",
			typeName: "map(string, cel.expr.conformance.proto3.TestAllTypes.NestedMessage)",
			isLeaf:   false,
		},
		{
			path:     "t.payload.repeated_nested_message[0].bb",
			typeName: "int",
			isLeaf:   true,
		},
		{
			path:     "t.payload.map_string_message[\"\"].bb",
			typeName: "int",
			isLeaf:   true,
		},
		{
			path:     "t.payload.map_int64_message[0].bb",
			typeName: "int",
			isLeaf:   true,
		},
		{
			path:     "t.payload.map_uint64_message[0u].bb",
			typeName: "int",
			isLeaf:   true,
		},
		{
			path:     "t.payload.map_bool_message[false].bb",
			typeName: "int",
			isLeaf:   true,
		},
	}
	for _, tc := range tcs {
		t.Run(tc.path, func(t *testing.T) {
			found := false
			for _, path := range paths {
				if path.path == tc.path {
					found = true
					if path.celType.String() != tc.typeName {
						t.Errorf("path %s has type %s, want %s", tc.path, path.celType.String(), tc.typeName)
					}
					if path.isLeaf != tc.isLeaf {
						t.Errorf("path %s has isLeaf %t, want %t", tc.path, path.isLeaf, tc.isLeaf)
					}
					break
				}
			}
			if !found {
				t.Errorf("path %s not found in field paths", tc.path)
			}
		})
	}

}

type fieldPathCycleNode struct {
	Val  int
	Next *fieldPathCycleNode
}

type fieldPathCycleRoot struct {
	Node *fieldPathCycleNode
}

func TestFieldPathsNonRootStructCycle(t *testing.T) {
	env, err := NewEnv(
		Types(types.NativeTypeFor[fieldPathCycleRoot](types.NativeTypeAlias("cycle.Root"))),
		Variable("r", ObjectType("cycle.Root")),
	)
	if err != nil {
		t.Fatalf("NewEnv() failed: %v", err)
	}
	paths := fieldPathsForType(env.CELTypeProvider(), "r", ObjectType("cycle.Root"))
	got := make(map[string]bool, len(paths))
	for _, p := range paths {
		got[p.path] = p.isLeaf
	}
	for path, wantLeaf := range map[string]bool{
		"r.Node":      false,
		"r.Node.Val":  true,
		"r.Node.Next": false,
	} {
		isLeaf, ok := got[path]
		if !ok {
			t.Errorf("expected path %q not found in %v", path, got)
		} else if isLeaf != wantLeaf {
			t.Errorf("path %q isLeaf = %v; want %v", path, isLeaf, wantLeaf)
		}
	}
	for _, forbidden := range []string{"r.Node.Next.Val", "r.Node.Next.Next"} {
		if _, ok := got[forbidden]; ok {
			t.Errorf("unexpected cyclic expansion path %q in %v", forbidden, got)
		}
	}
}

type fieldPathMutualA struct {
	Val int
	B   *fieldPathMutualB
}

type fieldPathMutualB struct {
	A *fieldPathMutualA
}

type fieldPathMutualRoot struct {
	Start *fieldPathMutualA
}

func TestFieldPathsMutualAndRootStructCycles(t *testing.T) {
	env, err := NewEnv(
		Types(
			types.NativeTypeFor[fieldPathCycleNode](types.NativeTypeAlias("cycle.Node")),
			types.NativeTypeFor[fieldPathMutualRoot](types.NativeTypeAlias("cycle.MutualRoot")),
		),
	)
	if err != nil {
		t.Fatalf("NewEnv() failed: %v", err)
	}
	collect := func(root string, typ *Type) map[string]bool {
		paths := fieldPathsForType(env.CELTypeProvider(), root, typ)
		got := make(map[string]bool, len(paths))
		for _, p := range paths {
			got[p.path] = p.isLeaf
		}
		return got
	}

	rootGot := collect("n", ObjectType("cycle.Node"))
	if isLeaf, ok := rootGot["n.Next"]; !ok || isLeaf {
		t.Errorf("root cycle n.Next = (present=%v, isLeaf=%v); want (true, false) in %v", ok, isLeaf, rootGot)
	}
	if _, ok := rootGot["n.Next.Val"]; ok {
		t.Errorf("unexpected cyclic expansion n.Next.Val in %v", rootGot)
	}

	mutualGot := collect("m", ObjectType("cycle.MutualRoot"))
	for path, wantLeaf := range map[string]bool{
		"m.Start":     false,
		"m.Start.Val": true,
		"m.Start.B":   false,
		"m.Start.B.A": false,
	} {
		if isLeaf, ok := mutualGot[path]; !ok || isLeaf != wantLeaf {
			t.Errorf("mutual cycle %q = (present=%v, isLeaf=%v); want (true, %v) in %v", path, ok, isLeaf, wantLeaf, mutualGot)
		}
	}
	if _, ok := mutualGot["m.Start.B.A.Val"]; ok {
		t.Errorf("unexpected cyclic expansion m.Start.B.A.Val in %v", mutualGot)
	}
}
