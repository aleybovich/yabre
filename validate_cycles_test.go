package yabre

import (
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// rulesFromEdges builds bool conditions from condition name -> {true.next, false.next}.
func rulesFromEdges(edges map[string][2]string) *Rules {
	rules := &Rules{Conditions: map[string]Condition{}}
	for name, next := range edges {
		rules.Conditions[name] = Condition{
			Name:  name,
			True:  &Decision{Next: next[0]},
			False: &Decision{Next: next[1]},
		}
	}
	return rules
}

func TestDetectConditionCycles(t *testing.T) {
	tests := []struct {
		name  string
		edges map[string][2]string
		want  []string // cycle paths, in reporting order
	}{
		{"no cycle", map[string][2]string{"a": {"b"}, "b": {"c"}, "c": {}}, nil},
		{"two paths to the same condition are not a cycle",
			map[string][2]string{"a": {"b", "c"}, "b": {"d"}, "c": {"d"}, "d": {}}, nil},
		{"missing next is not a cycle", map[string][2]string{"a": {"missing"}}, nil},
		{"self reference", map[string][2]string{"a": {"a"}}, []string{"a -> a"}},
		{"two conditions", map[string][2]string{"a": {"b"}, "b": {"a"}}, []string{"a -> b -> a"}},
		{"three conditions", map[string][2]string{"a": {"b"}, "b": {"c"}, "c": {"a"}}, []string{"a -> b -> c -> a"}},
		{"path keeps the direction of the cycle",
			map[string][2]string{"a": {"c"}, "c": {"b"}, "b": {"a"}}, []string{"a -> c -> b -> a"}},
		{"condition leading into a cycle is not part of it",
			map[string][2]string{"a": {"c"}, "c": {"b"}, "b": {"c"}}, []string{"b -> c -> b"}},
		{"both branches close the same cycle",
			map[string][2]string{"a": {"b", "b"}, "b": {"a", "a"}}, []string{"a -> b -> a"}},
		{"two separate cycles",
			map[string][2]string{"a": {"b"}, "b": {"a"}, "c": {"d"}, "d": {"c"}},
			[]string{"a -> b -> a", "c -> d -> c"}},
		{"two cycles sharing a condition",
			map[string][2]string{"a": {"b", "c"}, "b": {"a"}, "c": {"a"}},
			[]string{"a -> b -> a", "a -> c -> a"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Repeat because map iteration order is random: the result must not depend on it.
			for range 50 {
				var got []string
				for _, issue := range detectConditionCycles(rulesFromEdges(tt.edges)) {
					assert.Equal(t, SeverityError, issue.Severity)
					got = append(got, issue.Message)
				}
				var want []string
				for _, path := range tt.want {
					want = append(want, "circular dependency detected: "+path)
				}
				require.Equal(t, want, got)
			}
		})
	}
}

func TestDetectConditionCycles_SwitchCasesFromYAML(t *testing.T) {
	_, result, err := NewRulesLibrary(RulesLibrarySettings{FileSystem: fstest.MapFS{
		"cycle.yaml": &fstest.MapFile{Data: []byte(`
name: cycle
conditions:
  route:
    type: switch
    default: true
    check: function() { return "x"; }
    cases:
      x: { next: handle }
      default: { terminate: true }
  handle:
    check: function() { return true; }
    true: { next: route }
`)},
	}})
	require.NoError(t, err)
	require.Len(t, result.Errors, 1)
	assert.Equal(t, "cycle.handle", result.Errors[0].ConditionName)
	assert.Equal(t, "circular dependency detected: handle -> route -> handle", result.Errors[0].Message)
}
