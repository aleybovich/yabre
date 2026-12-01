package yabre

import (
	"errors"
	"os"
	"os/exec"
	"regexp"
	"sync"
	"testing"

	"github.com/dop251/goja"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type regressionCtx struct {
	N         int
	Limit     int
	Continued bool
	Caught    bool
}

func newRegressionRunner(t *testing.T, name string, options ...WithOption[regressionCtx]) *RulesRunner[regressionCtx] {
	t.Helper()
	library, _, err := NewRulesLibrary(RulesLibrarySettings{BasePath: "testdata/regressions"})
	require.NoError(t, err)
	runner, err := NewRulesRunnerFromLibrary(library, name, &regressionCtx{}, options...)
	require.NoError(t, err)
	return runner
}

// noPanic reports an escaped panic as a test failure so that the remaining tests still run.
func noPanic(t *testing.T, f func()) {
	t.Helper()
	defer func() {
		t.Helper()
		if r := recover(); r != nil {
			t.Fatalf("panic escaped: %v", r)
		}
	}()
	f()
}

func TestRegression01_CyclicRulesHitStepLimit(t *testing.T) {
	const childEnv = "YABRE_REGRESSION_CYCLE_CHILD"
	if os.Getenv(childEnv) == "1" {
		runner := newRegressionRunner(t, "regression-01-cycle")
		ctx := regressionCtx{N: 7}
		out, trace, err := runner.RunRulesWithTrace(&ctx, nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "10000")
		assert.Less(t, len(err.Error()), 200)
		assert.Same(t, &ctx, out)
		assert.Equal(t, 7, out.N)
		require.Len(t, trace, 20000) // 10,000 for each of the 2 conditions
		for _, e := range trace[:19999] {
			require.NoError(t, e.Error)
		}
		assert.Equal(t, err, trace[19999].Error)
		return
	}

	t.Run("cycle", func(t *testing.T) {
		// A Go stack overflow is fatal to the process, so it has to be observed from outside.
		cmd := exec.Command(os.Args[0], "-test.run=^TestRegression01_CyclicRulesHitStepLimit$")
		cmd.Env = append(os.Environ(), childEnv+"=1")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("child failed: %v\n%.600s", err, out)
		}
	})

	// The runner is shared so the budget must be fresh for each call.
	runner := newRegressionRunner(t, "regression-01-finite-loop")
	run := func(limit int) (*regressionCtx, error) {
		return runner.RunRules(&regressionCtx{Limit: limit}, nil)
	}

	t.Run("finite loop within the limit", func(t *testing.T) {
		for range 2 {
			out, err := run(10000)
			require.NoError(t, err)
			assert.Equal(t, 10000, out.N)
		}
	})

	t.Run("one evaluation over the limit", func(t *testing.T) {
		out, err := run(10001)
		require.Error(t, err)
		assert.Less(t, len(err.Error()), 200)
		assert.Equal(t, 10000, out.N)
	})

	t.Run("concurrent runs have their own budget", func(t *testing.T) {
		var wg sync.WaitGroup
		for range 4 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, err := run(4000)
				assert.NoError(t, err)
			}()
		}
		wg.Wait()
	})
}

func assertContextReplacementRejected(t *testing.T, ruleset string) {
	t.Helper()
	runner := newRegressionRunner(t, ruleset)
	noPanic(t, func() {
		ctx := regressionCtx{N: 7}
		out, err := runner.RunRules(&ctx, nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "context")
		assert.Same(t, &ctx, out)
		assert.Equal(t, regressionCtx{N: 7}, ctx)
	})
}

func TestRegression02_ContextReassignedToIncompatibleValue(t *testing.T) {
	assertContextReplacementRejected(t, "regression-02-context-reassigned")
}

func TestRegression03_ContextSetToNullOrUndefined(t *testing.T) {
	for _, v := range []string{"null", "undefined"} {
		t.Run(v, func(t *testing.T) {
			assertContextReplacementRejected(t, "regression-03-context-"+v)
		})
	}
}

func TestRegression04_SwitchResultToStringThrows(t *testing.T) {
	runner := newRegressionRunner(t, "regression-04-switch-tostring")
	noPanic(t, func() {
		_, trace, err := runner.RunRulesWithTrace(&regressionCtx{}, nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "toString failed")
		require.Len(t, trace, 2)
		require.Error(t, trace[1].Error)
		assert.Contains(t, trace[1].Error.Error(), "toString failed")
	})
}

func TestRegression05_VariadicGoFunctionPanics(t *testing.T) {
	t.Run("go panic becomes an error", func(t *testing.T) {
		runner := newRegressionRunner(t, "regression-05-go-function",
			WithGoFunction[regressionCtx]("fn", func(...any) (any, error) { panic("go panic") }))
		noPanic(t, func() {
			_, err := runner.RunRules(&regressionCtx{}, nil)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "panic recovered: go panic")
		})
	})

	t.Run("js exception passes through a go function", func(t *testing.T) {
		runner := newRegressionRunner(t, "regression-05-js-callback",
			WithGoFunction[regressionCtx]("fn", func(args ...any) (any, error) {
				return args[0].(func(goja.FunctionCall) goja.Value)(goja.FunctionCall{}), nil
			}))
		noPanic(t, func() {
			out, err := runner.RunRules(&regressionCtx{}, nil)
			require.NoError(t, err)
			assert.True(t, out.Caught)
		})
	})
}

func TestRegression06_DebugCallbackPanics(t *testing.T) {
	runner := newRegressionRunner(t, "regression-06-debug",
		WithDebugCallback[regressionCtx](func(...any) { panic("debug panic") }))
	noPanic(t, func() {
		_, err := runner.RunRules(&regressionCtx{}, nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "panic recovered: debug panic")
	})
}

func TestRegression07_NilContext(t *testing.T) {
	runner := newRegressionRunner(t, "regression-minimal")
	noPanic(t, func() {
		_, err := runner.RunRules(nil, nil)
		require.Error(t, err)
		_, _, err = runner.RunRulesWithTrace(nil, nil)
		require.Error(t, err)
	})
}

func TestRegression08_NilGoFunction(t *testing.T) {
	library, _, err := NewRulesLibrary(RulesLibrarySettings{BasePath: "testdata/regressions"})
	require.NoError(t, err)
	noPanic(t, func() {
		_, err := NewRulesRunnerFromLibrary(library, "regression-minimal", &regressionCtx{},
			WithGoFunction[regressionCtx]("fn", nil))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid go function signature")
	})
}

func TestRegression09_NilDecisionCallback(t *testing.T) {
	t.Run("explicit nil callback", func(t *testing.T) {
		runner := newRegressionRunner(t, "regression-minimal", WithDecisionCallback[regressionCtx](nil))
		noPanic(t, func() {
			_, err := runner.RunRules(&regressionCtx{}, nil)
			require.NoError(t, err)
		})
	})

	t.Run("directly built runner", func(t *testing.T) {
		runner := &RulesRunner[regressionCtx]{Rules: newRegressionRunner(t, "regression-minimal").Rules}
		noPanic(t, func() {
			_, err := runner.RunRules(&regressionCtx{}, nil)
			require.NoError(t, err)
		})
	})
}

func TestRegression10_ErrorOnlyGoFunction(t *testing.T) {
	sentinel := errors.New("sentinel")
	fail := WithGoFunction[regressionCtx]("fn", func() error { return sentinel })
	succeed := WithGoFunction[regressionCtx]("fn", func() error { return nil })

	t.Run("error aborts and keeps its chain", func(t *testing.T) {
		out, err := newRegressionRunner(t, "regression-10-error-only", fail).RunRules(&regressionCtx{}, nil)
		require.ErrorIs(t, err, sentinel)
		assert.False(t, out.Continued)
	})

	t.Run("error can be caught in js", func(t *testing.T) {
		out, err := newRegressionRunner(t, "regression-10-error-only-caught", fail).RunRules(&regressionCtx{}, nil)
		require.NoError(t, err)
		assert.True(t, out.Caught)
	})

	t.Run("nil error continues", func(t *testing.T) {
		out, err := newRegressionRunner(t, "regression-10-error-only", succeed).RunRules(&regressionCtx{}, nil)
		require.NoError(t, err)
		assert.True(t, out.Continued)
	})
}

func TestRegression11_OnlyFailingConditionHasTraceError(t *testing.T) {
	for _, tc := range []struct {
		ruleset string
		failing int
		entry   string // text of the failing entry's error
		err     string // prefix of the returned error
	}{
		{"regression-11-check", 2, "error evaluating check function third_check: Error: check failed",
			"error while evaluating condition 'third' (path: first -> second -> third): error evaluating check function third_check: Error: check failed"},
		{"regression-11-action", 1, "error running action: Error: action failed",
			"error while evaluating condition 'second' (path: first -> second): error running action: Error: action failed"},
		{"regression-11-missing-next", 1, "unexpected error: condition 'missing' not found",
			"error while evaluating condition 'second' (path: first -> second): unexpected error: condition 'missing' not found"},
	} {
		t.Run(tc.ruleset, func(t *testing.T) {
			runner := newRegressionRunner(t, tc.ruleset)
			_, trace, err := runner.RunRulesWithTrace(&regressionCtx{}, nil)
			require.Error(t, err)
			assert.Regexp(t, "^"+regexp.QuoteMeta(tc.err), err.Error())
			require.Len(t, trace, tc.failing+1)
			for i, e := range trace[:tc.failing] {
				assert.NoError(t, e.Error, "ancestor %s", e.ConditionName)
				assert.Equal(t, trace[i+1].ConditionName, e.NextCondition)
				assert.False(t, e.Terminated)
			}
			failing := trace[tc.failing]
			require.Error(t, failing.Error)
			assert.Regexp(t, "^"+tc.entry, failing.Error.Error())
			assert.ErrorIs(t, err, failing.Error)
			if tc.ruleset == "regression-11-check" {
				assert.True(t, trace[0].Result)
				assert.True(t, trace[0].HasAction)
				assert.Equal(t, "go", trace[1].SwitchResult)
			}
		})
	}
}
