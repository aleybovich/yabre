package yabre

import (
	"errors"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMaxConditionEvaluations_CustomLimit(t *testing.T) {
	for _, limit := range []int{1, 50, 20_000} {
		t.Run(fmt.Sprint(limit), func(t *testing.T) {
			runner := newRegressionRunner(t, "regression-01-finite-loop",
				WithMaxConditionEvaluations[regressionCtx](limit))

			out, err := runner.RunRules(&regressionCtx{Limit: limit}, nil)
			require.NoError(t, err)
			assert.Equal(t, limit, out.N)

			out, trace, err := runner.RunRulesWithTrace(&regressionCtx{Limit: limit + 1}, nil)
			require.ErrorContains(t, err, fmt.Sprintf("condition 'count' exceeded the limit of %d evaluations (path: count", limit))
			assert.Equal(t, limit, out.N)
			require.Len(t, trace, limit)
			assert.Equal(t, err, trace[limit-1].Error)
		})
	}
}

// Conditions must not be evaluated recursively: a million of them would overflow the Go stack.
func TestMaxConditionEvaluations_MillionEvaluations(t *testing.T) {
	if testing.Short() {
		t.Skip("takes several seconds under the race detector")
	}
	const limit = 1_000_000
	runner := newRegressionRunner(t, "regression-01-finite-loop",
		WithMaxConditionEvaluations[regressionCtx](limit))

	out, err := runner.RunRules(&regressionCtx{Limit: limit}, nil)
	require.NoError(t, err)
	assert.Equal(t, limit, out.N)
}

// The Go stack must stay the same size however many conditions are evaluated.
func TestRunCondition_StackDoesNotGrow(t *testing.T) {
	depthAt := map[int]int{}
	evaluated := 0
	runner := newRegressionRunner(t, "regression-01-cycle",
		WithMaxConditionEvaluations[regressionCtx](2500), // 2 conditions, 5000 evaluations
		WithDecisionCallback[regressionCtx](func(msg string, _ ...any) {
			if strings.HasPrefix(msg, "Evaluating condition") {
				evaluated++
				if evaluated == 1 || evaluated == 5000 {
					depthAt[evaluated] = runtime.Callers(0, make([]uintptr, 20_000))
				}
			}
		}))
	_, err := runner.RunRules(&regressionCtx{}, nil)
	require.Error(t, err)
	require.Equal(t, 5000, evaluated)
	assert.Equal(t, depthAt[1], depthAt[5000])
}

func TestMaxConditionEvaluations_InvalidLimit(t *testing.T) {
	library, _, err := NewRulesLibrary(RulesLibrarySettings{BasePath: "testdata/regressions"})
	require.NoError(t, err)
	for _, limit := range []int{-1, 0} {
		_, err := NewRulesRunnerFromLibrary(library, "regression-minimal", &regressionCtx{},
			WithMaxConditionEvaluations[regressionCtx](limit))
		assert.ErrorContains(t, err, "must be at least 1", "limit %d", limit)
	}
}

func TestMaxConditionEvaluations_DefaultForDirectlyBuiltRunner(t *testing.T) {
	runner := &RulesRunner[regressionCtx]{Rules: newRegressionRunner(t, "regression-01-finite-loop").Rules}
	_, err := runner.RunRules(&regressionCtx{Limit: 10_000}, nil)
	require.NoError(t, err)
	_, err = runner.RunRules(&regressionCtx{Limit: 10_001}, nil)
	require.ErrorContains(t, err, "10000")
}

func TestConditionPath(t *testing.T) {
	path := func(n int) string {
		var p conditionPath
		for i := 1; i <= n; i++ {
			p.add(fmt.Sprint(i))
		}
		assert.Equal(t, n, p.count)
		assert.LessOrEqual(t, len(p.first)+len(p.last), 10)
		return p.String()
	}
	assert.Equal(t, "1", path(1))
	assert.Equal(t, "1 -> 2 -> 3 -> 4 -> 5", path(5))
	assert.Equal(t, "1 -> 2 -> 3 -> 4 -> 5 -> 6", path(6))
	assert.Equal(t, "1 -> 2 -> 3 -> 4 -> 5 -> 6 -> 7 -> 8 -> 9 -> 10", path(10))
	assert.Equal(t, "1 -> 2 -> 3 -> 4 -> 5 -> ... -> 7 -> 8 -> 9 -> 10 -> 11", path(11))
	assert.Equal(t, "1 -> 2 -> 3 -> 4 -> 5 -> ... -> 996 -> 997 -> 998 -> 999 -> 1000", path(1000))
}

func TestErrorPath(t *testing.T) {
	// c1 -> c2 -> ... -> c<n>, and the last one calls a Go function that fails.
	run := func(n int) ([]TraceEntry, error, error) {
		sentinel := errors.New("sentinel")
		var y strings.Builder
		y.WriteString("name: chain\nconditions:\n")
		for i := 1; i < n; i++ {
			fmt.Fprintf(&y, "  c%d:\n    check: function() { return true; }\n    true: { next: c%d }\n", i, i+1)
		}
		fmt.Fprintf(&y, "  c%d:\n    check: function() { return fail(); }\n", n)
		library, _, err := NewRulesLibrary(RulesLibrarySettings{FileSystem: fstest.MapFS{
			"chain.yaml": &fstest.MapFile{Data: []byte(y.String())},
		}})
		require.NoError(t, err)
		runner, err := NewRulesRunnerFromLibrary(library, "chain", &regressionCtx{},
			WithGoFunction[regressionCtx]("fail", func() error { return sentinel }))
		require.NoError(t, err)
		start := runner.Rules.Conditions["c1"]
		_, trace, err := runner.RunRulesWithTrace(&regressionCtx{}, &start)
		return trace, err, sentinel
	}

	for n, prefix := range map[int]string{
		1:  "error evaluating check function c1_check: ",
		3:  "error while evaluating condition 'c3' (path: c1 -> c2 -> c3): error evaluating check function c3_check: ",
		10: "error while evaluating condition 'c10' (path: c1 -> c2 -> c3 -> c4 -> c5 -> c6 -> c7 -> c8 -> c9 -> c10): error evaluating",
		11: "error while evaluating condition 'c11' (path: c1 -> c2 -> c3 -> c4 -> c5 -> ... -> c7 -> c8 -> c9 -> c10 -> c11): error evaluating",
		50: "error while evaluating condition 'c50' (path: c1 -> c2 -> c3 -> c4 -> c5 -> ... -> c46 -> c47 -> c48 -> c49 -> c50): error evaluating",
	} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			trace, err, sentinel := run(n)
			require.ErrorIs(t, err, sentinel)
			assert.True(t, strings.HasPrefix(err.Error(), prefix), err.Error())
			assert.Equal(t, 1, strings.Count(err.Error(), "error evaluating check function"))
			require.Len(t, trace, n)
			assert.ErrorIs(t, trace[n-1].Error, sentinel)
			assert.NotContains(t, trace[n-1].Error.Error(), "path:")
		})
	}
}

func TestStepLimitErrorShowsPath(t *testing.T) {
	runner := newRegressionRunner(t, "regression-01-cycle", WithMaxConditionEvaluations[regressionCtx](10))
	_, err := runner.RunRules(&regressionCtx{}, nil)
	assert.EqualError(t, err, "condition 'first' exceeded the limit of 10 evaluations "+
		"(path: first -> second -> first -> second -> first -> ... -> second -> first -> second -> first -> second)")
}

// The size of an error must not depend on how many conditions were evaluated before it.
func TestDeepErrorMemory(t *testing.T) {
	const depth = 10_000
	runner := newRegressionRunner(t, "regression-12-deep-error")

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	_, err := runner.RunRules(&regressionCtx{Limit: depth}, nil)
	runtime.ReadMemStats(&after)

	require.Error(t, err)
	assert.Less(t, after.TotalAlloc-before.TotalAlloc, uint64(200<<20))
	assert.Contains(t, err.Error(), "Error: deep failure")
	assert.Less(t, len(err.Error()), 300)
}

// A run without repeats always ends, so it must not be limited whatever its length.
func TestMaxConditionEvaluations_ChainWithoutRepeatsIsNotLimited(t *testing.T) {
	const length = 500
	var y strings.Builder
	y.WriteString("name: chain\nconditions:\n")
	for i := 1; i < length; i++ {
		fmt.Fprintf(&y, "  c%d:\n    check: function() { return true; }\n    true: { next: c%d }\n", i, i+1)
	}
	fmt.Fprintf(&y, "  c%d:\n    check: function() { return true; }\n", length)
	library, _, err := NewRulesLibrary(RulesLibrarySettings{FileSystem: fstest.MapFS{
		"chain.yaml": &fstest.MapFile{Data: []byte(y.String())},
	}})
	require.NoError(t, err)
	runner, err := NewRulesRunnerFromLibrary(library, "chain", &regressionCtx{},
		WithMaxConditionEvaluations[regressionCtx](1))
	require.NoError(t, err)

	start := runner.Rules.Conditions["c1"]
	_, trace, err := runner.RunRulesWithTrace(&regressionCtx{}, &start)
	require.NoError(t, err)
	assert.Len(t, trace, length)
}

func TestMaxConditionEvaluations_SeparateLoopsAreCountedSeparately(t *testing.T) {
	runner := newRegressionRunner(t, "regression-13-two-loops", WithMaxConditionEvaluations[regressionCtx](50))
	out, err := runner.RunRules(&regressionCtx{Limit: 50}, nil)
	require.NoError(t, err)
	assert.Equal(t, 100, out.N)

	_, err = runner.RunRules(&regressionCtx{Limit: 51}, nil)
	require.ErrorContains(t, err, "condition 'first_loop' exceeded the limit of 50 evaluations")
}

// The inner loop is evaluated 12 times in total (4 rounds of 3), and the outer one 5 times.
func TestMaxConditionEvaluations_NestedLoopsAddUp(t *testing.T) {
	run := func(limit int) error {
		runner := newRegressionRunner(t, "regression-13-nested-loops", WithMaxConditionEvaluations[regressionCtx](limit))
		_, err := runner.RunRules(&regressionCtx{}, nil)
		return err
	}
	require.NoError(t, run(12))
	require.ErrorContains(t, run(11), "condition 'inner' exceeded the limit of 11 evaluations")
}
